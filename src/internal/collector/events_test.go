package collector

import (
	"testing"
	"time"

	"github.com/patrolon/patrolon-protocol/domain"

	"github.com/patrolon/patrolon-agent-linux/src/internal/docker"
)

func dockerEvent(action string, at time.Duration, attrs map[string]string) docker.Event {
	e := docker.Event{Type: "container", Action: action, TimeNano: int64(time.Hour + at)}
	e.Actor.ID = "0123456789abcdef"
	e.Actor.Attributes = map[string]string{"name": "web"}
	for k, v := range attrs {
		e.Actor.Attributes[k] = v
	}
	return e
}

func TestNormalize(t *testing.T) {
	n := &Normalizer{AgentID: "a1"}
	tests := []struct {
		in       docker.Event
		typ      string
		severity domain.Severity
		key, val string
	}{
		{dockerEvent("start", 0, nil), domain.EventContainerStart, domain.SeverityInfo, "name", "web"},
		{dockerEvent("die", 1, map[string]string{"exitCode": "1"}), domain.EventContainerDie, domain.SeverityCritical, "exitCode", "1"},
		{dockerEvent("die", 2, map[string]string{"exitCode": "0"}), domain.EventContainerDie, domain.SeverityInfo, "exitCode", "0"},
		{dockerEvent("oom", 3, nil), domain.EventContainerOOM, domain.SeverityCritical, "name", "web"},
		{dockerEvent("health_status: unhealthy", 4, nil), domain.EventContainerHealth, domain.SeverityWarning, "health", "unhealthy"},
		{dockerEvent("health_status: healthy", 5, nil), domain.EventContainerHealth, domain.SeverityInfo, "health", "healthy"},
		{dockerEvent("kill", 6, map[string]string{"signal": "15"}), "", "", "", ""},
		{dockerEvent("die", 7, map[string]string{"exitCode": "143"}), domain.EventContainerDie, domain.SeverityInfo, "requested", "true"},
		{dockerEvent("stop", 8, nil), domain.EventContainerStop, domain.SeverityInfo, "name", "web"},
		{dockerEvent("kill", 9, map[string]string{"signal": "1"}), "", "", "", ""},
		{dockerEvent("die", 10, map[string]string{"exitCode": "2"}), domain.EventContainerDie, domain.SeverityCritical, "requested", ""},
		{dockerEvent("create", 11, nil), "", "", "", ""},
	}
	ids := map[string]bool{}
	for _, tc := range tests {
		got, ok := n.Normalize(tc.in)
		if ok != (tc.typ != "") {
			t.Fatalf("%s: reported = %v", tc.in.Action, ok)
		}
		if !ok {
			continue
		}
		if got.Type != tc.typ || got.Severity != tc.severity || got.Data[tc.key] != tc.val ||
			got.ResourceID != "web" || ids[got.ID] {
			t.Errorf("%s: %+v", tc.in.Action, got)
		}
		ids[got.ID] = true
		if again, _ := n.Normalize(tc.in); again.ID != got.ID {
			t.Errorf("%s: unstable id", tc.in.Action)
		}
	}
}
