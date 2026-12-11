package watcher

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

type fakeSource struct {
	services []core.Service
	err      error
	lists    atomic.Int32
	watch    func(ctx context.Context, trigger chan<- struct{})
}

func (f *fakeSource) List(context.Context) ([]core.Service, error) {
	f.lists.Add(1)
	return f.services, f.err
}

func (f *fakeSource) Watch(ctx context.Context, trigger chan<- struct{}) {
	if f.watch != nil {
		f.watch(ctx, trigger)
	}
}

type MockProcessor struct {
	calls             int
	ProcessedServices []core.Service
	ReturnErr         error
}

func (m *MockProcessor) Name() string { return "Mock" }
func (m *MockProcessor) Process(services []core.Service) error {
	m.calls++
	m.ProcessedServices = services
	return m.ReturnErr
}

func TestSyncAll_Success(t *testing.T) {
	src := &fakeSource{services: []core.Service{{Name: "a"}}}
	proc := &MockProcessor{ReturnErr: errors.New("logged, not fatal")}
	var healthy atomic.Bool

	New(src, time.Minute, []core.Processor{proc}, &healthy).SyncAll(context.Background())

	if !healthy.Load() || proc.calls != 1 || len(proc.ProcessedServices) != 1 {
		t.Errorf("healthy=%v calls=%d services=%v", healthy.Load(), proc.calls, proc.ProcessedServices)
	}
}

func TestSyncAll_ListErrorSkipsProcessors(t *testing.T) {
	src := &fakeSource{err: errors.New("api down")}
	proc := &MockProcessor{}
	var healthy atomic.Bool
	healthy.Store(true)

	New(src, time.Minute, []core.Processor{proc}, &healthy).SyncAll(context.Background())

	if healthy.Load() {
		t.Error("expected unhealthy after list failure")
	}
	if proc.calls != 0 {
		t.Error("processors must not run on a failed (possibly partial) list")
	}
}

func TestStart_TriggerAndTickerResync(t *testing.T) {
	src := &fakeSource{watch: func(ctx context.Context, trigger chan<- struct{}) {
		notify(trigger)
		notify(trigger) // coalesced with the pending one
		<-ctx.Done()
	}}
	var healthy atomic.Bool
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	New(src, 30*time.Millisecond, nil, &healthy).Start(ctx)

	// initial + at least one trigger + at least one tick
	if n := src.lists.Load(); n < 3 {
		t.Errorf("expected >= 3 lists, got %d", n)
	}
}
