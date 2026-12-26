package main

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/patrolon/patrolon-agent-linux/src/internal/core"
)

func TestRunWithoutPairingCode(t *testing.T) {
	env := map[string]string{
		"PATROLON_CORE_URL":    "http://127.0.0.1:1",
		"PATROLON_DATA_DIR":    t.TempDir(),
		"PATROLON_DOCKER_HOST": "unix:///nonexistent",
		"PATROLON_HOST_NAME":   "h",
	}
	err := run(context.Background(), func(k string) string { return env[k] }, io.Discard)
	if !errors.Is(err, core.ErrNotPaired) {
		t.Fatalf("err = %v", err)
	}
}
