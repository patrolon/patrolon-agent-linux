package collector

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/patrolon/patrolon-protocol/domain"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func netDev(rx, tx string) string {
	line := func(name string) string { return name + ": " + rx + " 0 0 0 0 0 0 0 " + tx + " 0 0 0 0 0 0 0\n" }
	return "Inter-|   Receive | Transmit\n face |bytes |bytes\n" + line("lo") + line("eth0") + line("veth12") +
		"tunl0: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n"
}

func TestHost(t *testing.T) {
	proc, sys := t.TempDir(), t.TempDir()
	write(t, proc, map[string]string{
		"stat":      "cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 1 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1 1\nctxt 5\n",
		"meminfo":   "MemTotal:  1000 kB\nMemAvailable: 250 kB\n",
		"loadavg":   "1.50 1.00 0.50 1/100 1234\n",
		"uptime":    "3600.5 100\n",
		"1/net/dev": netDev("1000", "2000"),
	})
	write(t, sys, map[string]string{"class/net/eth0/operstate": "up\n"})
	h := &Host{Proc: proc, Sys: sys, Disks: map[string]string{"data": proc, "gone": "/nonexistent"}}

	if _, err := h.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	write(t, proc, map[string]string{
		"stat":      "cpu  200 0 200 1600 0 0 0 0 0 0\ncpu0 1 1 1 1 1 1 1 1\ncpu1 1 1 1 1 1 1 1 1\ncpu2 1 1 1 1 1 1 1 1\n",
		"1/net/dev": netDev("5000", "9000"),
	})
	b, err := h.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	values := map[string]map[string]float64{}
	for _, s := range b.Samples {
		values[s.EntityID] = s.Values
	}
	host := values[""]
	if host[domain.MetricCPUCount] != 3 || host["cpuPercent"] != 20 || host["memoryPercent"] != 75 || host["load1"] != 1.5 || host["uptimeSeconds"] != 3600.5 {
		t.Errorf("host = %v", host)
	}
	if values["disk:data"]["totalBytes"] <= 0 {
		t.Errorf("disk = %v", values["disk:data"])
	}
	if values["net:eth0"]["rxBytesPerSec"] <= 0 {
		t.Errorf("eth0 = %v", values["net:eth0"])
	}
	status := map[string]domain.Status{}
	for _, r := range b.Resources {
		status[r.ID] = r.Status
	}
	if len(status) != 3 || status["net:eth0"] != domain.StatusHealthy || status["disk:gone"] != domain.StatusUnknown {
		t.Errorf("resources = %v", status)
	}
}
