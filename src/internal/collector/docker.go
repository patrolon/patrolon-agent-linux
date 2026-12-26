package collector

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/patrolon/patrolon-protocol/domain"

	"github.com/patrolon/patrolon-agent-linux/src/internal/docker"
)

// Docker reports containers and their resource usage.
type Docker struct {
	Client *docker.Client
	Log    *slog.Logger

	refused bool

	net  rates
	cpus map[string]docker.Stats
}

// Name implements Collector.
func (*Docker) Name() string { return "docker" }

const statsWorkers = 8

// Collect implements Collector.
func (d *Docker) Collect(ctx context.Context) (Batch, error) {
	containers, err := d.Client.Containers(ctx)
	// A proxy that refuses the list shows no containers. The rest of the
	// inventory must still reach Core.
	if errors.Is(err, docker.ErrForbidden) {
		if !d.refused {
			d.refused = true
			d.Log.Warn("docker proxy refuses the container list; no containers are reported")
		}
		return Batch{}, nil
	}
	d.refused = false
	if err != nil {
		return Batch{}, err
	}
	now := time.Now().UTC()
	b := Batch{}
	stats := make([]*docker.Stats, len(containers))
	var wg sync.WaitGroup
	limit := make(chan struct{}, statsWorkers)
	for i, c := range containers {
		b.Resources = append(b.Resources, d.resource(c))
		if c.State != "running" {
			continue
		}
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			// A container may vanish between list and stats.
			if s, err := d.Client.Stats(ctx, c.ID); err == nil {
				stats[i] = &s
			}
		})
	}
	wg.Wait()

	previous := d.cpus
	d.cpus = map[string]docker.Stats{}
	for i, s := range stats {
		if s == nil {
			continue
		}
		id := containers[i].ID
		d.cpus[id] = *s
		b.Samples = append(b.Samples, domain.MetricSample{
			EntityID: b.Resources[i].ID, At: now,
			Values: d.values(id, now, previous[id], *s),
		})
	}
	maps.DeleteFunc(d.net, func(id string, _ struct {
		at   time.Time
		a, b float64
	},
	) bool {
		_, ok := d.cpus[id]
		return !ok
	})
	return b, nil
}

func (d *Docker) values(id string, now time.Time, prev, s docker.Stats) map[string]float64 {
	// Page cache that can be reclaimed is not counted, as in "docker stats".
	used := s.Memory.Usage
	cache, ok := s.Memory.Stats["inactive_file"]
	if !ok {
		cache = s.Memory.Stats["total_inactive_file"]
	}
	if cache < used {
		used -= cache
	}
	v := map[string]float64{
		domain.MetricMemoryUsedBytes:  float64(used),
		domain.MetricMemoryTotalBytes: float64(s.Memory.Limit),
		domain.MetricMemoryPercent:    percent(float64(used), float64(s.Memory.Limit)),
	}
	if prev.CPU.System > 0 && s.CPU.System > prev.CPU.System && s.CPU.Usage.Total >= prev.CPU.Usage.Total {
		// 100 means one full CPU, as in "docker stats".
		v[domain.MetricCPUPercent] = percent(float64(s.CPU.Usage.Total-prev.CPU.Usage.Total),
			float64(s.CPU.System-prev.CPU.System)) * float64(max(s.CPU.OnlineCPUs, 1))
	}
	var rx, tx uint64
	for _, n := range s.Networks {
		rx += n.RxBytes
		tx += n.TxBytes
	}
	if r := d.net.rate(id, now, float64(rx), float64(tx)); r != nil {
		v[domain.MetricRxBytesPerSec], v[domain.MetricTxBytesPerSec] = r[0], r[1]
	}
	return v
}

func (d *Docker) resource(c docker.Container) domain.Resource {
	// Status reads like "Up 5 minutes (unhealthy)".
	health := ""
	switch {
	case strings.Contains(c.Status, "(healthy)"):
		health = "healthy"
	case strings.Contains(c.Status, "(unhealthy)"):
		health = "unhealthy"
	case strings.Contains(c.Status, "(health: starting)"):
		health = "starting"
	}

	status := domain.StatusUnknown
	switch c.State {
	case "running":
		switch health {
		case "unhealthy":
			status = domain.StatusDegraded
		case "starting":
			status = domain.StatusUnknown
		default:
			status = domain.StatusHealthy
		}
	case "paused", "restarting":
		status = domain.StatusDegraded
	case "exited", "dead":
		status = domain.StatusDown
	}

	attrs := map[string]string{"image": c.Image, "containerId": c.ID, "state": c.State}
	if health != "" {
		attrs["health"] = health
	}
	for key, value := range c.Labels {
		switch {
		case key == "com.docker.compose.project":
			attrs["composeProject"] = value
		case key == "com.docker.compose.service":
			attrs["composeService"] = value
		case strings.HasPrefix(key, "patrolon."):
			attrs[key] = value
		}
	}
	r := resource(domain.KindContainer, c.Name(), c.Name(), status)
	r.Attributes = attrs
	return r
}
