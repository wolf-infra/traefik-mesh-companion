package watcher

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// Source discovers services (Docker socket or Kubernetes API).
type Source interface {
	// List returns every discovered service, or an error if the view may be incomplete.
	List(ctx context.Context) ([]core.Service, error)
	// Watch blocks until ctx is done, sending on trigger whenever a re-sync is useful.
	Watch(ctx context.Context, trigger chan<- struct{})
}

// Watcher runs the sync loop: full list on every interval or change, then all processors.
type Watcher struct {
	src        Source
	interval   time.Duration
	processors []core.Processor
	isHealthy  *atomic.Bool
}

func New(src Source, interval time.Duration, processors []core.Processor, isHealthy *atomic.Bool) *Watcher {
	return &Watcher{src: src, interval: interval, processors: processors, isHealthy: isHealthy}
}

func (w *Watcher) Start(ctx context.Context) {
	trigger := make(chan struct{}, 1)
	go w.src.Watch(ctx, trigger)

	w.SyncAll(ctx)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done(): // The Kill Switch for tests and graceful shutdowns
			slog.Info("Stopping watcher gracefully")
			return
		case <-trigger:
			w.SyncAll(ctx)
		case <-ticker.C:
			w.SyncAll(ctx)
		}
	}
}

func (w *Watcher) SyncAll(ctx context.Context) {
	services, err := w.src.List(ctx)
	if err != nil {
		// Never hand processors a partial view: cleanup would delete live records.
		slog.Error("Error listing services", "error", err)
		w.isHealthy.Store(false)
		return
	}

	// If we successfully communicated with the source, we are healthy!
	w.isHealthy.Store(true)

	for _, p := range w.processors {
		if err := p.Process(services); err != nil {
			slog.Error("Processor error", "processor", p.Name(), "error", err)
		}
	}
}

// notify sends a coalesced trigger: if one is already pending, this is a no-op.
func notify(trigger chan<- struct{}) {
	select {
	case trigger <- struct{}{}:
	default:
	}
}
