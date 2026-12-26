// Package config loads the agent configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config is the local agent configuration. Core may override intervals.
type Config struct {
	CoreURL     *url.URL
	PairingCode string
	DataDir     string
	DockerHost  string
	// HostName overrides the name reported by the Docker daemon.
	HostName          string
	HostProc          string
	HostSys           string
	DiskPaths         map[string]string
	BufferMaxBytes    int64
	LogLevel          slog.Level
	LogFormat         string
	MetricsInterval   time.Duration
	HeartbeatInterval time.Duration
}

// DefaultDockerHost is the socket served by dockerproxy.
const DefaultDockerHost = "unix:///run/patrolon/docker.sock"

// Load reads the configuration using getenv, usually os.Getenv.
func Load(getenv func(string) string) (Config, error) {
	def := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}
	c := Config{
		PairingCode:       strings.ToUpper(strings.TrimSpace(getenv("PATROLON_PAIRING_CODE"))),
		DataDir:           def("PATROLON_DATA_DIR", "/var/lib/patrolon"),
		DockerHost:        def("PATROLON_DOCKER_HOST", DefaultDockerHost),
		HostName:          getenv("PATROLON_HOST_NAME"),
		HostProc:          def("HOST_PROC", "/proc"),
		HostSys:           def("HOST_SYS", "/sys"),
		BufferMaxBytes:    32 << 20,
		LogFormat:         def("PATROLON_LOG_FORMAT", "json"),
		MetricsInterval:   10 * time.Second,
		HeartbeatInterval: 30 * time.Second,
	}

	raw := getenv("PATROLON_CORE_URL")
	if raw == "" {
		return Config{}, errors.New("PATROLON_CORE_URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		// The value is not echoed: it may carry credentials.
		return Config{}, errors.New("PATROLON_CORE_URL: want http(s)://host without credentials or query")
	}
	// Plain HTTP exposes the access token and all data to the network, so it
	// needs an explicit yes unless it stays on this machine.
	if u.Scheme == "http" && !loopback(u.Hostname()) && getenv("PATROLON_ALLOW_HTTP") != "true" {
		return Config{}, errors.New("PATROLON_CORE_URL: http to another machine is not encrypted; use https or set PATROLON_ALLOW_HTTP=true")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	c.CoreURL = u

	if v := getenv("PATROLON_LOG_LEVEL"); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(v)); err != nil {
			return Config{}, fmt.Errorf("PATROLON_LOG_LEVEL: %w", err)
		}
	}
	if c.LogFormat != "json" && c.LogFormat != "text" {
		return Config{}, fmt.Errorf("PATROLON_LOG_FORMAT: want json or text, got %q", c.LogFormat)
	}
	if v := getenv("PATROLON_METRICS_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return Config{}, fmt.Errorf("PATROLON_METRICS_INTERVAL: want a duration of at least 1s, got %q", v)
		}
		c.MetricsInterval = d
	}
	if v := getenv("PATROLON_BUFFER_MAX_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1<<20 {
			return Config{}, fmt.Errorf("PATROLON_BUFFER_MAX_BYTES: want at least 1048576, got %q", v)
		}
		c.BufferMaxBytes = n
	}
	if c.DiskPaths, err = diskPaths(getenv("PATROLON_DISK_PATHS"), c.DataDir); err != nil {
		return Config{}, err
	}
	return c, nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// diskPaths parses "name=/path,..." and defaults to the data volume.
func diskPaths(v, dataDir string) (map[string]string, error) {
	if v == "" {
		return map[string]string{"data": dataDir}, nil
	}
	out := map[string]string{}
	for item := range strings.SplitSeq(v, ",") {
		name, path, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok || name == "" || !strings.HasPrefix(path, "/") {
			return nil, fmt.Errorf("PATROLON_DISK_PATHS: want name=/path, got %q", item)
		}
		out[name] = path
	}
	return out, nil
}
