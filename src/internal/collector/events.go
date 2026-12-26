package collector

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/patrolon/patrolon-protocol/domain"

	"github.com/patrolon/patrolon-agent-linux/src/internal/docker"
)

// A die this soon after a stop signal was asked for by a user or a tool.
const requestedWindow = time.Minute

// Normalizer turns Docker events into domain events. AgentID keeps event ids
// unique across hosts.
type Normalizer struct {
	AgentID string
	killed  map[string]int64
}

// Normalize returns false for events that are not reported.
func (n *Normalizer) Normalize(e docker.Event) (domain.Event, bool) {
	if e.Type != "container" || e.Actor.ID == "" {
		return domain.Event{}, false
	}
	attrs := e.Actor.Attributes
	name := attrs["name"]
	if name == "" {
		name = e.Actor.ID
	}
	data := map[string]string{"name": name, "containerId": e.Actor.ID}
	if image := attrs["image"]; image != "" {
		data["image"] = image
	}
	out := domain.Event{Severity: domain.SeverityInfo, Data: data}

	action, detail, _ := strings.Cut(e.Action, ":")
	switch action {
	case "kill":
		// SIGINT, SIGQUIT, SIGKILL and SIGTERM stop; SIGHUP and others do not.
		switch attrs["signal"] {
		case "2", "3", "9", "15":
			if n.killed == nil {
				n.killed = map[string]int64{}
			}
			n.killed[e.Actor.ID] = e.TimeNano
		}
		return domain.Event{}, false
	case "start":
		out.Type = domain.EventContainerStart
		delete(n.killed, e.Actor.ID)
	case "stop":
		out.Type = domain.EventContainerStop
	case "die":
		out.Type = domain.EventContainerDie
		if code, err := strconv.Atoi(attrs["exitCode"]); err == nil {
			data[domain.DataExitCode] = attrs["exitCode"]
			if code != 0 {
				out.Severity = domain.SeverityCritical
			}
		}
		if at, ok := n.killed[e.Actor.ID]; ok && e.TimeNano-at <= int64(requestedWindow) {
			data[domain.DataRequested] = "true"
			out.Severity = domain.SeverityInfo
		}
		delete(n.killed, e.Actor.ID)
	case "oom":
		out.Type = domain.EventContainerOOM
		out.Severity = domain.SeverityCritical
	case "health_status":
		out.Type = domain.EventContainerHealth
		status := strings.TrimSpace(detail)
		data[domain.DataHealth] = status
		if status == "unhealthy" {
			out.Severity = domain.SeverityWarning
		}
	default:
		return domain.Event{}, false
	}

	// The external id of the container; Core resolves it.
	out.ResourceID = name
	out.OccurredAt = time.Unix(0, e.TimeNano).UTC()
	// Derived from the source, so a replayed event keeps its ID.
	out.ID = fmt.Sprintf("%s-%d-%.12s-%s", n.AgentID, e.TimeNano, e.Actor.ID, action)
	return out, true
}
