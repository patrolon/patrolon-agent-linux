// Package docker is the small part of the Engine API the agent reads.
package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client reaches dockerproxy over a unix socket or TCP.
type Client struct {
	http *http.Client
	base string
}

// New accepts unix:///path and tcp://host:port.
func New(host string) (*Client, error) {
	network, address, ok := strings.Cut(host, "://")
	if !ok || address == "" || (network != "unix" && network != "tcp") {
		return nil, fmt.Errorf("docker host: want unix:///path or tcp://host:port, got %q", host)
	}
	transport := &http.Transport{}
	base := "http://" + address
	if network == "unix" {
		base = "http://docker"
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", address)
		}
	}
	return &Client{http: &http.Client{Transport: transport}, base: base}, nil
}

// ErrForbidden means the proxy's policy refuses the request; retrying soon
// will not help.
var ErrForbidden = errors.New("refused by the docker proxy")

// Info describes the daemon's host.
type Info struct {
	Name            string `json:"Name"`
	ServerVersion   string `json:"ServerVersion"`
	OperatingSystem string `json:"OperatingSystem"`
}

// Container is one entry of the container list.
type Container struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Image  string            `json:"Image"`
	State  string            `json:"State"`
	Status string            `json:"Status"`
	Labels map[string]string `json:"Labels"`
}

// Name is the container name without the leading slash.
func (c Container) Name() string {
	if len(c.Names) == 0 {
		return c.ID
	}
	return strings.TrimPrefix(c.Names[0], "/")
}

// Stats is a one shot resource usage sample.
type Stats struct {
	CPU struct {
		Usage struct {
			Total uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		System     uint64 `json:"system_cpu_usage"`
		OnlineCPUs int    `json:"online_cpus"`
	} `json:"cpu_stats"`
	Memory struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

// Event is one entry of the event stream.
type Event struct {
	Type   string `json:"Type"`
	Action string `json:"Action"`
	Actor  struct {
		ID         string            `json:"ID"`
		Attributes map[string]string `json:"Attributes"`
	} `json:"Actor"`
	TimeNano int64 `json:"timeNano"`
}

func (c *Client) do(ctx context.Context, path string, query url.Values) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		_ = res.Body.Close()
		if res.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("docker %s: %w", path, ErrForbidden)
		}
		return nil, fmt.Errorf("docker %s: %s", path, res.Status)
	}
	return res.Body, nil
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, err := c.do(ctx, path, query)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	return json.NewDecoder(io.LimitReader(body, 32<<20)).Decode(out)
}

// Info returns the daemon information.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var out Info
	err := c.get(ctx, "/info", nil, &out)
	return out, err
}

// Containers lists all containers.
func (c *Client) Containers(ctx context.Context) ([]Container, error) {
	var out []Container
	err := c.get(ctx, "/containers/json", url.Values{"all": {"1"}}, &out)
	return out, err
}

// Stats samples one running container without waiting for a second reading.
func (c *Client) Stats(ctx context.Context, id string) (Stats, error) {
	var out Stats
	err := c.get(ctx, "/containers/"+url.PathEscape(id)+"/stats",
		url.Values{"stream": {"false"}, "one-shot": {"true"}}, &out)
	return out, err
}

// Events streams container events from sinceNano until ctx ends, the
// connection drops or handle fails.
func (c *Client) Events(ctx context.Context, sinceNano int64, handle func(Event) error) error {
	query := url.Values{"filters": {`{"type":["container"]}`}}
	if sinceNano > 0 {
		query.Set("since", strconv.FormatInt(sinceNano/1e9, 10)+"."+fmt.Sprintf("%09d", sinceNano%1e9))
	}
	body, err := c.do(ctx, "/events", query)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	dec := json.NewDecoder(body)
	for {
		var e Event
		if err := dec.Decode(&e); err != nil {
			return err
		}
		if err := handle(e); err != nil {
			return err
		}
	}
}
