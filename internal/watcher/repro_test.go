package watcher

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// deadlineClient records whether ContainerList received a bounded context.
type deadlineClient struct {
	MockDockerClient
	hasDeadline bool
}

func (d *deadlineClient) ContainerList(ctx context.Context, o client.ContainerListOptions) (client.ContainerListResult, error) {
	_, d.hasDeadline = ctx.Deadline()
	return d.MockDockerClient.ContainerList(ctx, o)
}

// Claim 1: a hung daemon must not block SyncAll forever (Kubernetes.List caps at 30s).
func TestRepro_DockerListIsBounded(t *testing.T) {
	cli := &deadlineClient{}
	if _, err := (&Docker{cli: cli}).List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !cli.hasDeadline {
		t.Error("ContainerList called without a deadline: a hung Docker daemon blocks SyncAll forever")
	}
}

// Claim 2a: events missed while the stream was down must be caught by a resync on reconnect.
func TestRepro_DockerWatchResyncsAfterReconnect(t *testing.T) {
	errs := make(chan error, 1)
	cli := &MockDockerClient{MsgChan: make(chan events.Message), ErrChan: errs}
	d := &Docker{cli: cli, retry: time.Millisecond}
	trigger := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errs <- errors.New("stream broke") // stream drops; a container starts during the retry delay
	go d.Watch(ctx, trigger)

	select {
	case <-trigger:
	case <-time.After(time.Second):
		t.Fatal("no resync after the event stream reconnected: changes during the outage wait for SYNC_INTERVAL")
	}
}

// raceClient: the stream takes 50ms to connect; a container starts right after the first
// List snapshot. Its start event is lost if nobody is subscribed yet.
type raceClient struct {
	mu         sync.Mutex
	subscribed bool
	started    bool
	lists      atomic.Int32
	msgs       chan events.Message
}

func (r *raceClient) ContainerList(context.Context, client.ContainerListOptions) (client.ContainerListResult, error) {
	r.lists.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	var items []container.Summary
	if r.started {
		items = []container.Summary{{Names: []string{"/app"}, Labels: map[string]string{"traefik.enable": "true"}}}
	} else {
		r.started = true // container starts just after this snapshot
		if r.subscribed {
			r.msgs <- events.Message{Action: "start"}
		}
	}
	return client.ContainerListResult{Items: items}, nil
}

func (r *raceClient) Events(context.Context, client.EventsListOptions) client.EventsResult {
	time.Sleep(50 * time.Millisecond) // connection latency
	r.mu.Lock()
	r.subscribed = true
	r.mu.Unlock()
	return client.EventsResult{Messages: r.msgs, Err: make(chan error)}
}

// Claim 2b: a container started between the initial List and the stream connecting must be
// synced before SYNC_INTERVAL.
func TestRepro_StartupGapBetweenListAndStream(t *testing.T) {
	cli := &raceClient{msgs: make(chan events.Message, 1)}
	var healthy atomic.Bool
	w := New(&Docker{cli: cli, retry: time.Millisecond}, time.Hour, []core.Processor{&MockProcessor{}}, &healthy)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	w.Start(ctx)

	if n := cli.lists.Load(); n < 2 {
		t.Errorf("lists=%d: a container started before the event stream connected is not synced until SYNC_INTERVAL", n)
	}
}
