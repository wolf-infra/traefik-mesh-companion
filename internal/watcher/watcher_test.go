package watcher

import (
	"context"
	"errors"
	"reflect"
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

type orderProcessor struct {
	name  string
	log   *[]string
	err   error
	count *int
}

func (p orderProcessor) Name() string { return p.name }
func (p orderProcessor) Process(services []core.Service) error {
	*p.log = append(*p.log, p.name)
	*p.count = len(services)
	return p.err
}

func TestSyncAll_EveryProcessorRunsInOrder(t *testing.T) {
	var log []string
	var aCount, bCount, cCount int
	procs := []core.Processor{
		orderProcessor{"a", &log, errors.New("a fails"), &aCount},
		orderProcessor{"b", &log, nil, &bCount},
		orderProcessor{"c", &log, errors.New("c fails"), &cCount},
	}
	src := &fakeSource{services: []core.Service{{Name: "x"}, {Name: "y"}}}
	var healthy atomic.Bool
	New(src, time.Minute, procs, &healthy).SyncAll(context.Background())

	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(log, want) {
		t.Errorf("order = %v, want %v (a failure must not stop the others)", log, want)
	}
	if aCount != 2 || bCount != 2 || cCount != 2 {
		t.Errorf("each processor should see both services: %d %d %d", aCount, bCount, cCount)
	}
}

func TestSyncAll_EmptyListStillRunsProcessors(t *testing.T) {
	// An empty but successful list is real state: processors must run so cleanup can happen.
	// Each provider's delete guard (core.DeleteGuard) holds a sudden mass deletion.
	proc := &MockProcessor{}
	var healthy atomic.Bool
	New(&fakeSource{}, time.Minute, []core.Processor{proc}, &healthy).SyncAll(context.Background())
	if proc.calls != 1 || !healthy.Load() {
		t.Errorf("calls=%d healthy=%v", proc.calls, healthy.Load())
	}
}

func TestSyncAll_HealthFollowsTheSource(t *testing.T) {
	src := &fakeSource{}
	var healthy atomic.Bool
	w := New(src, time.Minute, nil, &healthy)
	steps := []struct {
		err  error
		want bool
	}{{nil, true}, {errors.New("down"), false}, {errors.New("still down"), false}, {nil, true}}
	for i, s := range steps {
		src.err = s.err
		w.SyncAll(context.Background())
		if healthy.Load() != s.want {
			t.Errorf("step %d: healthy = %v, want %v", i, healthy.Load(), s.want)
		}
	}
}

func TestNotify(t *testing.T) {
	buffered := make(chan struct{}, 1)
	notify(buffered)
	notify(buffered) // must not block when one is already pending
	if len(buffered) != 1 {
		t.Errorf("pending triggers = %d, want 1", len(buffered))
	}

	done := make(chan struct{})
	go func() { notify(make(chan struct{})); close(done) }() // nobody listening
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("notify blocked on an unbuffered channel without a receiver")
	}
}

func TestStart_ReturnsWhenCancelled(t *testing.T) {
	src := &fakeSource{}
	var healthy atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() { New(src, time.Hour, nil, &healthy).Start(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start did not return after cancellation")
	}
	if src.lists.Load() != 1 {
		t.Errorf("lists = %d, want the initial sync only", src.lists.Load())
	}
}
