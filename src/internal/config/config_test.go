package config

import (
	"log/slog"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestAllowHTTP(t *testing.T) {
	m := map[string]string{"PATROLON_CORE_URL": "http://core:8080", "PATROLON_ALLOW_HTTP": "true"}
	if _, err := Load(env(m)); err != nil {
		t.Fatal(err)
	}
	m["PATROLON_ALLOW_HTTP"] = "1"
	if _, err := Load(env(m)); err == nil {
		t.Fatal("only \"true\" is a yes")
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{"PATROLON_CORE_URL": "https://core.lan:8080/"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DockerHost != DefaultDockerHost || c.MetricsInterval != 10*time.Second || c.HostProc != "/proc" ||
		c.DiskPaths["data"] != "/var/lib/patrolon" || c.CoreURL.String() != "https://core.lan:8080" {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name, key, value string
		wantErr          bool
	}{
		{"missing core url", "PATROLON_CORE_URL", "", true},
		{"loopback http", "PATROLON_CORE_URL", "http://127.0.0.1:8080", false},
		{"localhost http", "PATROLON_CORE_URL", "http://localhost", false},
		{"ipv6 loopback http", "PATROLON_CORE_URL", "http://[::1]:8080", false},
		{"remote http", "PATROLON_CORE_URL", "http://core:8080", true},
		{"lan http", "PATROLON_CORE_URL", "http://192.168.1.2", true},
		{"lookalike http", "PATROLON_CORE_URL", "http://localhost.example", true},
		{"core url scheme", "PATROLON_CORE_URL", "ftp://core", true},
		{"core url credentials", "PATROLON_CORE_URL", "https://u:p@core", true},
		{"level", "PATROLON_LOG_LEVEL", "debug", false},
		{"bad level", "PATROLON_LOG_LEVEL", "loud", true},
		{"bad format", "PATROLON_LOG_FORMAT", "xml", true},
		{"short interval", "PATROLON_METRICS_INTERVAL", "10ms", true},
		{"bad interval", "PATROLON_METRICS_INTERVAL", "soon", true},
		{"small buffer", "PATROLON_BUFFER_MAX_BYTES", "10", true},
		{"disks", "PATROLON_DISK_PATHS", "root=/host/root, data=/d", false},
		{"bad disks", "PATROLON_DISK_PATHS", "root", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]string{"PATROLON_CORE_URL": "https://core"}
			m[tc.key] = tc.value
			c, err := Load(env(m))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.value == "debug" && c.LogLevel != slog.LevelDebug {
				t.Fatalf("level = %v", c.LogLevel)
			}
		})
	}
}
