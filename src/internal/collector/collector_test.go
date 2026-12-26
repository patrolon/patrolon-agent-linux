package collector

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/patrolon/patrolon-protocol/domain"
)

type fake struct{ err error }

func (fake) Name() string { return "fake" }

func (f fake) Collect(context.Context) (Batch, error) {
	return Batch{
		Resources: []domain.Resource{{ID: "r"}},
		Samples:   []domain.MetricSample{{EntityID: "r"}},
	}, f.err
}

type sink chan Batch

func (s sink) Publish(_ context.Context, b Batch) error {
	s <- b
	return errors.New("full")
}

func TestRun(t *testing.T) {
	for name, tc := range map[string]struct {
		second             error
		resources, samples int
	}{
		"complete": {nil, 2, 2},
		"partial":  {errors.New("boom"), 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			s := make(sink, 4)
			refresh := make(chan struct{}, 1)
			done := make(chan struct{})
			go func() {
				Run(ctx, slog.New(slog.DiscardHandler), func() time.Duration { return time.Hour }, refresh, s, fake{}, fake{tc.second})
				close(done)
			}()
			b := <-s
			if len(b.Resources) != tc.resources || len(b.Samples) != tc.samples || (tc.second != nil && b.Resources != nil) {
				t.Errorf("batch = %+v", b)
			}
			refresh <- struct{}{}
			select {
			case <-s:
			case <-time.After(3 * time.Second):
				t.Error("refresh ignored")
			}
			cancel()
			<-done
		})
	}
}
