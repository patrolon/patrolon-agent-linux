package agent

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/patrolon/patrolon-protocol/agentmsg"
	"github.com/patrolon/patrolon-protocol/domain"
	"github.com/patrolon/patrolon-protocol/envelope"
	"github.com/patrolon/patrolon-protocol/restapi"

	"github.com/patrolon/patrolon-agent-linux/src/internal/config"
	"github.com/patrolon/patrolon-agent-linux/src/internal/docker"
)

// fakeCore implements pairing, auth and the agent socket as the contract says.
type fakeCore struct {
	t  *testing.T
	mu sync.Mutex

	public   ed25519.PublicKey
	pairings []restapi.PairingRequest
	sessions int
	ack      bool
	frames   []envelope.Envelope
	conn     *websocket.Conn
}

func (f *fakeCore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch r.URL.Path {
	case "/api/v1/pairing":
		var req restapi.PairingRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		key, err := base64.StdEncoding.DecodeString(req.PublicKey)
		if err != nil || !strings.HasPrefix(req.Code, "CODE") || req.Platform != "agent" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.public = key
		f.pairings = append(f.pairings, req)
		f.mu.Unlock()
		reply(restapi.PairingResponse{ID: "agent1"})
	case "/api/v1/auth/challenge":
		reply(restapi.ChallengeResponse{Challenge: "nonce"})
	case "/api/v1/auth/token":
		var req restapi.TokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		sig, _ := base64.StdEncoding.DecodeString(req.Signature)
		f.mu.Lock()
		ok := req.ID == "agent1" && ed25519.Verify(f.public, []byte(restapi.ChallengePrefix+"nonce"), sig)
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(restapi.TokenResponse{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Minute)})
	case "/api/v1/agent/connect":
		f.socket(w, r)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeCore) socket(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Sec-WebSocket-Protocol"), restapi.BearerPrefix+"tok") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{restapi.Subprotocol}})
	if err != nil {
		f.t.Error(err)
		return
	}
	defer func() { _ = conn.CloseNow() }()
	f.mu.Lock()
	f.sessions++
	f.conn = conn
	f.mu.Unlock()
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var e envelope.Envelope
		if err := json.Unmarshal(data, &e); err != nil || e.Validate() != nil || e.Seq == 0 {
			f.t.Errorf("bad frame %s", data)
			return
		}
		f.mu.Lock()
		f.frames = append(f.frames, e)
		ack := f.ack
		f.mu.Unlock()
		switch {
		case e.Type == agentmsg.TypeHello:
			send(r.Context(), conn, agentmsg.TypeWelcome, agentmsg.Welcome{
				CoreVersion: "test", Config: agentmsg.Config{MetricsIntervalSeconds: 1, HeartbeatIntervalSeconds: 1},
			})
		case e.Type != agentmsg.TypeHeartbeat && ack:
			send(r.Context(), conn, agentmsg.TypeAck, agentmsg.Ack{Seq: e.Seq})
		}
	}
}

func send(ctx context.Context, conn *websocket.Conn, typ string, payload any) {
	e, _ := envelope.New(typ, "s", payload)
	data, _ := json.Marshal(e)
	_ = conn.Write(ctx, websocket.MessageText, data)
}

func (f *fakeCore) payloads(typ string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.frames {
		if e.Type == typ {
			out = append(out, string(e.Payload))
		}
	}
	return out
}

func (f *fakeCore) events() []domain.Event {
	var out []domain.Event
	for _, p := range f.payloads(agentmsg.TypeEventsBatch) {
		var b agentmsg.EventsBatch
		_ = json.Unmarshal([]byte(p), &b)
		out = append(out, b.Events...)
	}
	return out
}

func (f *fakeCore) set(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

// fakeDocker is the daemon behind its proxy. Like Docker it replays events from "since", so a
// stream left over from a stopped agent cannot swallow one.
type fakeDocker struct {
	mu sync.Mutex
	// refuse holds paths a proxy policy denies; asked counts them.
	refuse map[string]bool
	asked  map[string]int
	events []docker.Event
}

func (d *fakeDocker) emit(n int) {
	e := docker.Event{Type: "container", Action: "die", TimeNano: time.Unix(2_000_000_000, int64(n)).UnixNano()}
	e.Actor.ID = "c1"
	e.Actor.Attributes = map[string]string{"name": "web", "exitCode": "1"}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, e)
}

func (d *fakeDocker) stream(w http.ResponseWriter, r *http.Request) {
	seconds, nanos, _ := strings.Cut(r.URL.Query().Get("since"), ".")
	s, _ := strconv.ParseInt(seconds, 10, 64)
	n, _ := strconv.ParseInt(nanos, 10, 64)
	since := s*1e9 + n
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
	next := 0
	for r.Context().Err() == nil {
		d.mu.Lock()
		pending := d.events[next:]
		next = len(d.events)
		d.mu.Unlock()
		for _, e := range pending {
			if e.TimeNano >= since {
				_ = json.NewEncoder(w).Encode(e)
				_ = http.NewResponseController(w).Flush()
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (d *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	refused := d.refuse[r.URL.Path]
	if refused {
		if d.asked == nil {
			d.asked = map[string]int{}
		}
		d.asked[r.URL.Path]++
	}
	d.mu.Unlock()
	if refused {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/info":
		_, _ = io.WriteString(w, `{"Name":"nas","ServerVersion":"28.0","OperatingSystem":"Debian"}`)
	case "/containers/json":
		_, _ = io.WriteString(w, `[{"Id":"c1","Names":["/web"],"Image":"nginx","State":"running","Status":"Up (healthy)",
			"Labels":{"com.docker.compose.project":"p"}},{"Id":"c2","Names":["/db"],"State":"exited","Status":"Exited (1)"}]`)
	case "/containers/c1/stats":
		_, _ = io.WriteString(w, `{"cpu_stats":{"cpu_usage":{"total_usage":10},"system_cpu_usage":100,"online_cpus":2},
			"memory_stats":{"usage":60,"limit":100,"stats":{"inactive_file":10}}}`)
	case "/events":
		d.stream(w, r)
	default:
		w.WriteHeader(http.StatusForbidden)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type env struct {
	core *fakeCore
	dock *fakeDocker
	cfg  config.Config
}

func setup(t *testing.T) *env {
	t.Helper()
	core := &fakeCore{t: t, ack: true}
	coreServer := httptest.NewServer(core)
	t.Cleanup(coreServer.Close)
	dock := &fakeDocker{}
	dockServer := httptest.NewServer(dock)
	t.Cleanup(dockServer.Close)

	proc := t.TempDir()
	for name, body := range map[string]string{
		"stat": "cpu  1 0 1 8 0 0 0 0\n", "meminfo": "MemTotal: 100 kB\nMemAvailable: 50 kB\n",
		"loadavg": "0 0 0 1/1 1\n", "uptime": "1 1\n", "1/net/dev": "header\n",
	} {
		p := filepath.Join(proc, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u, err := url.Parse(coreServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	return &env{core: core, dock: dock, cfg: config.Config{
		CoreURL: u, PairingCode: "CODE2345", DataDir: data,
		DockerHost: "tcp://" + dockServer.Listener.Addr().String(),
		HostProc:   proc, HostSys: proc, DiskPaths: map[string]string{"data": data},
		BufferMaxBytes: 1 << 20, MetricsInterval: time.Second, HeartbeatInterval: time.Second,
	}}
}

// run starts the agent and returns a function that stops it.
func (e *env) run(t *testing.T) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, e.cfg, "1.2.3", slog.New(slog.DiscardHandler)) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("agent did not stop")
		}
	})
	// Also stops the agent when the test fails early.
	t.Cleanup(stop)
	return stop
}

func TestEndToEnd(t *testing.T) {
	e := setup(t)
	stop := e.run(t)

	eventually(t, "inventory", func() bool { return len(e.core.payloads(agentmsg.TypeInventorySnapshot)) > 0 })
	eventually(t, "metrics", func() bool {
		return strings.Contains(strings.Join(e.core.payloads(agentmsg.TypeMetricsBatch), ""), `"entityId":"web"`)
	})
	eventually(t, "heartbeat", func() bool { return len(e.core.payloads(agentmsg.TypeHeartbeat)) > 0 })

	var hello agentmsg.Hello
	if err := json.Unmarshal([]byte(e.core.payloads(agentmsg.TypeHello)[0]), &hello); err != nil {
		t.Fatal(err)
	}
	if hello.AgentVersion != "1.2.3" || hello.Host.ID != "agent1" || hello.Host.Name != "nas" {
		t.Errorf("hello = %+v", hello)
	}
	inventory := e.core.payloads(agentmsg.TypeInventorySnapshot)[0]
	for _, want := range []string{`"externalId":"web"`, `"status":"healthy"`, `"status":"down"`, `"composeProject":"p"`, `"externalId":"disk:data"`} {
		if !strings.Contains(inventory, want) {
			t.Errorf("inventory lacks %s: %s", want, inventory)
		}
	}

	e.dock.emit(1)
	eventually(t, "event", func() bool { return len(e.core.events()) == 1 })
	if got := e.core.events()[0]; got.Type != domain.EventContainerDie || got.Data["exitCode"] != "1" {
		t.Errorf("event = %+v", got)
	}

	// Core drops the connection without acknowledging: the event is sent again.
	e.core.set(func() { e.core.ack = false })
	e.dock.emit(2)
	eventually(t, "unacked event", func() bool { return len(e.core.events()) == 2 })
	e.core.set(func() { e.core.ack = true; _ = e.core.conn.CloseNow() })
	eventually(t, "redelivery", func() bool { return len(e.core.events()) == 3 })
	events := e.core.events()
	if events[1].ID != events[2].ID || events[1].ID == events[0].ID {
		t.Errorf("ids = %s %s %s", events[0].ID, events[1].ID, events[2].ID)
	}
	eventsDir := filepath.Join(e.cfg.DataDir, "buffer", "events")
	eventually(t, "ack to empty the buffer", func() bool {
		entries, err := os.ReadDir(eventsDir)
		return err == nil && len(entries) == 0
	})

	// A restart keeps the identity, even with the same code still set.
	stop()
	sessions := 0
	e.core.set(func() { sessions = e.core.sessions })
	stop = e.run(t)
	eventually(t, "reconnect", func() (ok bool) { e.core.set(func() { ok = e.core.sessions > sessions }); return ok })
	e.core.set(func() {
		if len(e.core.pairings) != 1 || e.core.pairings[0].Name != "nas" {
			t.Errorf("pairings = %+v", e.core.pairings)
		}
	})
	stop()

	// A new code pairs again.
	e.cfg.PairingCode = "CODE9999"
	stop = e.run(t)
	eventually(t, "new pairing", func() (ok bool) { e.core.set(func() { ok = len(e.core.pairings) == 2 }); return ok })
	stop()

	data, err := os.ReadFile(filepath.Join(e.cfg.DataDir, "identity.json"))
	if err != nil || strings.Contains(string(data), "CODE") {
		t.Errorf("identity must not keep the code: %v", err)
	}
}

// Events that happen while Core is away are delivered first on reconnect.
func TestOfflineBuffering(t *testing.T) {
	e := setup(t)
	stop := e.run(t)
	eventually(t, "session", func() bool { return len(e.core.payloads(agentmsg.TypeHello)) > 0 })
	stop()

	// Core is unreachable, but the agent is already paired.
	reachable := e.cfg.CoreURL
	e.cfg.CoreURL = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
	stop = e.run(t)
	e.dock.emit(3)
	eventsDir := filepath.Join(e.cfg.DataDir, "buffer", "events")
	eventually(t, "buffered event", func() bool {
		entries, _ := os.ReadDir(eventsDir)
		return slices.ContainsFunc(entries, func(f os.DirEntry) bool { return strings.HasSuffix(f.Name(), ".json") })
	})
	stop()

	e.cfg.CoreURL = reachable
	e.core.set(func() { e.core.frames = nil })
	e.run(t)
	eventually(t, "delivery", func() bool { return len(e.core.events()) == 1 })
}

func TestWithoutDocker(t *testing.T) {
	e := setup(t)
	e.cfg.DockerHost = "none"
	e.run(t)
	eventually(t, "inventory", func() bool {
		return strings.Contains(strings.Join(e.core.payloads(agentmsg.TypeInventorySnapshot), ""), `"externalId":"disk:data"`)
	})
}

// A proxy policy may refuse groups; the rest keeps working without retry loops.
func TestProxyRefusals(t *testing.T) {
	e := setup(t)
	e.dock.refuse = map[string]bool{"/containers/json": true, "/events": true, "/info": true}
	e.run(t)
	eventually(t, "host inventory", func() bool {
		return strings.Contains(strings.Join(e.core.payloads(agentmsg.TypeInventorySnapshot), ""), "disk:data")
	})
	eventually(t, "heartbeats", func() bool { return len(e.core.payloads(agentmsg.TypeHeartbeat)) > 2 })
	e.dock.mu.Lock()
	defer e.dock.mu.Unlock()
	if n := e.dock.asked["/events"]; n != 1 {
		t.Errorf("events asked %d times", n)
	}
	// The list is asked once per metrics interval, not in a loop.
	if n := e.dock.asked["/containers/json"]; n < 1 || n > 6 {
		t.Errorf("list asked %d times", n)
	}
}

func TestRefusedPairing(t *testing.T) {
	e := setup(t)
	e.cfg.PairingCode = "WRONG"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := Run(ctx, e.cfg, "1", slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "pairing refused") {
		t.Fatalf("err = %v", err)
	}
}
