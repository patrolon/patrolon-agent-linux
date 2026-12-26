// Package agent wires identity, collectors and the connection to Core.
package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patrolon/patrolon-protocol/agentmsg"
	"github.com/patrolon/patrolon-protocol/domain"

	"github.com/patrolon/patrolon-agent-linux/src/internal/buffer"
	"github.com/patrolon/patrolon-agent-linux/src/internal/collector"
	"github.com/patrolon/patrolon-agent-linux/src/internal/config"
	"github.com/patrolon/patrolon-agent-linux/src/internal/core"
	"github.com/patrolon/patrolon-agent-linux/src/internal/docker"
	"github.com/patrolon/patrolon-agent-linux/src/internal/uplink"
)

// Run pairs if needed and reports to Core until ctx ends.
func Run(ctx context.Context, cfg config.Config, version string, log *slog.Logger) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	// "none" is for hosts without Docker.
	var dockerClient *docker.Client
	if cfg.DockerHost != "none" {
		var err error
		if dockerClient, err = docker.New(cfg.DockerHost); err != nil {
			return err
		}
	}
	if cfg.CoreURL.Scheme == "http" {
		log.Warn("core connection is not encrypted; use https outside a trusted network")
	}

	var info docker.Info
	if dockerClient != nil {
		var err error
		if info, err = dockerClient.Info(ctx); err != nil {
			log.Warn("docker unavailable", "error", err)
		}
	}
	name := cfg.HostName
	if name == "" {
		name = info.Name
	}
	if name == "" {
		var err error
		if name, err = os.Hostname(); err != nil {
			return fmt.Errorf("hostname: %w", err)
		}
	}

	// Redirects would resend the pairing code or signature elsewhere.
	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	api := core.Client{Base: cfg.CoreURL, HTTP: httpClient}
	identity, err := pair(ctx, log, api, cfg, name)
	if err != nil || ctx.Err() != nil {
		return err
	}

	buf, err := buffer.Open(filepath.Join(cfg.DataDir, "buffer"), cfg.BufferMaxBytes)
	if err != nil {
		return fmt.Errorf("buffer: %w", err)
	}

	ws := *cfg.CoreURL
	ws.Scheme = "ws" + strings.TrimPrefix(ws.Scheme, "http")
	ws.Path += "/api/v1/agent/connect"

	link := uplink.New(uplink.Options{
		URL:  ws.String(),
		HTTP: httpClient,
		Token: func(ctx context.Context) (string, error) {
			return api.Token(ctx, identity)
		},
		Hello: func() agentmsg.Hello {
			labels := map[string]string{}
			if info.ServerVersion != "" {
				labels["dockerVersion"] = info.ServerVersion
				labels["osName"] = info.OperatingSystem
			}
			return agentmsg.Hello{AgentVersion: version, Host: domain.Host{
				ID: identity.ID, Name: name, OS: "linux", Arch: runtime.GOARCH,
				Status: domain.StatusHealthy, LastSeen: time.Now().UTC(), Labels: labels,
			}}
		},
		Buffer:  buf,
		Log:     log,
		Metrics: cfg.MetricsInterval, Heartbeat: cfg.HeartbeatInterval,
	})

	refresh := make(chan struct{}, 1)
	var wg sync.WaitGroup
	wg.Go(func() { link.Run(ctx) })
	collectors := []collector.Collector{
		&collector.Host{Proc: cfg.HostProc, Sys: cfg.HostSys, Disks: cfg.DiskPaths},
	}
	if dockerClient != nil {
		collectors = append(collectors, &collector.Docker{Client: dockerClient, Log: log})
		wg.Go(func() {
			watch(ctx, log, dockerClient, link, identity.ID, filepath.Join(cfg.DataDir, "events.cursor"), refresh)
		})
	}
	collector.Run(ctx, log, link.MetricsInterval, refresh, link, collectors...)
	wg.Wait()
	return nil
}

// pair retries while Core is unreachable and gives up when it refuses.
func pair(ctx context.Context, log *slog.Logger, api core.Client, cfg config.Config, name string) (core.Identity, error) {
	delay := time.Second
	for {
		attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
		id, err := api.LoadOrPair(attempt, cfg.DataDir, name, cfg.PairingCode)
		cancel()
		var status *core.StatusError
		var pathErr *fs.PathError
		switch {
		case err == nil:
			return id, nil
		case ctx.Err() != nil:
			return core.Identity{}, nil
		case errors.Is(err, core.ErrNotPaired), errors.As(err, &pathErr):
			return core.Identity{}, err
		case errors.As(err, &status) && core.Permanent(err):
			return core.Identity{}, fmt.Errorf("pairing refused (the code is single use and short lived): %w", err)
		}
		log.Warn("pairing failed, retrying", "error", err, "retryIn", delay)
		select {
		case <-ctx.Done():
			return core.Identity{}, nil
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

const refusedRetry = 5 * time.Minute

// watch follows Docker events. The cursor is saved after an event is buffered:
// a restart replays nothing lost, and replayed events keep their ID. Events
// that are not reported (healthcheck execs are frequent) cost no disk write.
func watch(ctx context.Context, log *slog.Logger, c *docker.Client, link *uplink.Uplink, agentID, cursorPath string, refresh chan<- struct{}) {
	normalizer := &collector.Normalizer{AgentID: agentID}
	var cursor int64
	if data, err := os.ReadFile(cursorPath); err == nil { //nolint:gosec // configured data directory
		cursor, _ = strconv.ParseInt(string(data), 10, 64)
	} else {
		cursor = time.Now().UnixNano()
		saveCursor(log, cursorPath, cursor)
	}
	refused := false
	for {
		// One past the cursor: that event is already buffered.
		err := c.Events(ctx, cursor+1, func(e docker.Event) error {
			if event, ok := normalizer.Normalize(e); ok {
				if err := link.Event(event); err != nil {
					return fmt.Errorf("buffer event: %w", err)
				}
				saveCursor(log, cursorPath, max(cursor, e.TimeNano))
			}
			cursor = max(cursor, e.TimeNano)
			// Exec events come from healthchecks and change nothing listed.
			if !strings.HasPrefix(e.Action, "exec_") {
				select {
				case refresh <- struct{}{}:
				default:
				}
			}
			return nil
		})
		if ctx.Err() != nil {
			return
		}
		delay := 2 * time.Second
		if errors.Is(err, docker.ErrForbidden) {
			// The policy changes only when the proxy restarts.
			delay = refusedRetry
			if !refused {
				log.Warn("docker proxy refuses events; container events are not reported")
			}
		} else {
			log.Warn("docker event stream ended", "error", err)
		}
		refused = errors.Is(err, docker.ErrForbidden)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func saveCursor(log *slog.Logger, path string, nano int64) {
	if err := buffer.WriteFile(path, []byte(strconv.FormatInt(nano, 10))); err != nil {
		log.Error("save event cursor", "error", err)
	}
}
