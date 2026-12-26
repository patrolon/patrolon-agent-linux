package collector

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/patrolon/patrolon-protocol/domain"
)

// Host reads machine metrics, disks and network interfaces.
type Host struct {
	Proc  string
	Sys   string
	Disks map[string]string

	cpuBusy, cpuTotal uint64
	net               rates
}

// Name implements Collector.
func (*Host) Name() string { return "host" }

// Collect implements Collector.
func (h *Host) Collect(context.Context) (Batch, error) {
	now := time.Now().UTC()
	values, err := h.system()
	if err != nil {
		return Batch{}, err
	}
	b := Batch{Samples: []domain.MetricSample{{At: now, Values: values}}}

	names := make([]string, 0, len(h.Disks))
	for name := range h.Disks {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		r := resource(domain.KindDisk, "disk:"+name, name, domain.StatusUnknown)
		r.Attributes = map[string]string{"path": h.Disks[name]}
		var fs syscall.Statfs_t
		if err := syscall.Statfs(h.Disks[name], &fs); err == nil && fs.Blocks > 0 {
			size := uint64(fs.Bsize) //nolint:gosec,unconvert // block size is positive; type differs per OS
			total, free, avail := fs.Blocks*size, fs.Bfree*size, fs.Bavail*size
			used := total - free
			r.Status = domain.StatusHealthy
			b.Samples = append(b.Samples, domain.MetricSample{EntityID: r.ID, At: now, Values: map[string]float64{
				domain.MetricUsedBytes: float64(used), domain.MetricTotalBytes: float64(total),
				domain.MetricDiskPercent: percent(float64(used), float64(used+avail)),
			}})
		}
		b.Resources = append(b.Resources, r)
	}

	if err := h.interfaces(&b, now); err != nil {
		return Batch{}, err
	}
	return b, nil
}

// The external id identifies a resource towards Core and is stable across
// restarts and container recreation. Containers use their name, which cannot
// contain ":", so the prefixes of the other kinds do not collide.
func resource(kind domain.ResourceKind, externalID, name string, status domain.Status) domain.Resource {
	return domain.Resource{ID: externalID, Kind: kind, ExternalID: externalID, Name: name, Status: status}
}

func percent(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return part / whole * 100
}

func (h *Host) lines(name string) ([][]string, error) {
	f, err := os.Open(filepath.Join(h.Proc, name)) //nolint:gosec // configured proc path
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out [][]string
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		if fields := strings.Fields(strings.ReplaceAll(s.Text(), ":", " ")); len(fields) > 0 {
			out = append(out, fields)
		}
	}
	return out, s.Err()
}

func number(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

func (h *Host) system() (map[string]float64, error) {
	values := map[string]float64{}

	stat, err := h.lines("stat")
	if err != nil {
		return nil, err
	}
	// /proc/stat lists every online CPU of the machine, whatever the cpuset or
	// quota of this container, unlike runtime.NumCPU.
	cpus := 0
	for _, f := range stat {
		if n, ok := strings.CutPrefix(f[0], "cpu"); ok && n != "" {
			cpus++
		}
		if f[0] != "cpu" || len(f) < 9 {
			continue
		}
		var total, idle uint64
		// user nice system idle iowait irq softirq steal; guest is in user.
		for i, s := range f[1:9] {
			v, _ := strconv.ParseUint(s, 10, 64)
			total += v
			if i == 3 || i == 4 {
				idle += v
			}
		}
		busy := total - idle
		if h.cpuTotal > 0 && total > h.cpuTotal && busy >= h.cpuBusy {
			values[domain.MetricCPUPercent] = percent(float64(busy-h.cpuBusy), float64(total-h.cpuTotal))
		}
		h.cpuBusy, h.cpuTotal = busy, total
	}

	if cpus > 0 {
		values[domain.MetricCPUCount] = float64(cpus)
	}

	mem, err := h.lines("meminfo")
	if err != nil {
		return nil, err
	}
	kib := map[string]float64{}
	for _, f := range mem {
		if len(f) > 1 {
			kib[f[0]] = number(f[1])
		}
	}
	total, available := kib["MemTotal"]*1024, kib["MemAvailable"]*1024
	if total <= 0 {
		return nil, fmt.Errorf("meminfo: no MemTotal")
	}
	values[domain.MetricMemoryTotalBytes] = total
	values[domain.MetricMemoryUsedBytes] = total - available
	values[domain.MetricMemoryPercent] = percent(total-available, total)

	load, err := h.lines("loadavg")
	if err != nil {
		return nil, err
	}
	if len(load) > 0 && len(load[0]) >= 3 {
		values[domain.MetricLoad1], values[domain.MetricLoad5], values[domain.MetricLoad15] = number(load[0][0]), number(load[0][1]), number(load[0][2])
	}
	uptime, err := h.lines("uptime")
	if err != nil {
		return nil, err
	}
	if len(uptime) > 0 {
		values[domain.MetricUptimeSeconds] = number(uptime[0][0])
	}
	return values, nil
}

func (h *Host) interfaces(b *Batch, now time.Time) error {
	// Process 1 lives in the host network namespace; "self" would be the agent's.
	lines, err := h.lines("1/net/dev")
	if err != nil {
		return err
	}
	for _, f := range lines {
		name := f[0]
		if len(f) < 17 || name == "lo" || name == "docker0" || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "br-") {
			continue
		}
		status := domain.StatusUnknown
		state, err := os.ReadFile(filepath.Join(h.Sys, "class/net", name, "operstate")) //nolint:gosec // name comes from the kernel
		if err == nil {
			switch strings.TrimSpace(string(state)) {
			case "up":
				status = domain.StatusHealthy
			case "down":
				status = domain.StatusDown
			}
		}
		// Kernels create idle tunnel devices (tunl0, sit0, ...) nobody uses.
		if status != domain.StatusHealthy && number(f[1]) == 0 && number(f[9]) == 0 {
			continue
		}
		r := resource(domain.KindInterface, "net:"+name, name, status)
		b.Resources = append(b.Resources, r)
		if values := h.net.rate(name, now, number(f[1]), number(f[9])); values != nil {
			b.Samples = append(b.Samples, domain.MetricSample{EntityID: r.ID, At: now, Values: map[string]float64{
				domain.MetricRxBytesPerSec: values[0], domain.MetricTxBytesPerSec: values[1],
			}})
		}
	}
	return nil
}

// rates turns growing counters into per second values.
type rates map[string]struct {
	at   time.Time
	a, b float64
}

func (r *rates) rate(key string, at time.Time, a, b float64) []float64 {
	if *r == nil {
		*r = rates{}
	}
	prev, ok := (*r)[key]
	(*r)[key] = struct {
		at   time.Time
		a, b float64
	}{at, a, b}
	seconds := at.Sub(prev.at).Seconds()
	// A counter that shrank was reset.
	if !ok || seconds <= 0 || a < prev.a || b < prev.b {
		return nil
	}
	return []float64{(a - prev.a) / seconds, (b - prev.b) / seconds}
}
