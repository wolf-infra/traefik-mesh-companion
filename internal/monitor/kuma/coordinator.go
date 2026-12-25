package kuma

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
)

type AttachPayload struct {
	MonitorID   int64             `json:"monitor_id"`
	MonitorName string            `json:"monitor_name"`
	Hosts       []string          `json:"hosts"`
	Labels      map[string]string `json:"labels"`
}

// Coordinator serializes status page updates. In server mode it owns a queue (fed locally and
// over HTTP by clients); in client mode it forwards requests to the server. A client without a
// server URL runs standalone and keeps its own queue.
type Coordinator struct {
	cfg           *Config
	dryRun        bool                      // a client logs its requests instead of sending them
	statusManager func() *StatusPageManager // the current connection's, nil while disconnected
	lost          func()                    // reports a dropped connection
	attachQueue   chan AttachPayload
	settle        time.Duration // pause after a change so Kuma's database settles
	http          *http.Client

	// queued holds the last request accepted per monitor, queued or applied. Every cycle
	// re-sends every monitor's request: an unchanged one is skipped, so it neither fills the
	// queue for the monitors behind it nor costs a pass. A failed one is forgotten, so retried.
	mu     sync.Mutex
	queued map[int64]AttachPayload
}

func NewCoordinator(cfg *Config, dryRun bool, sm func() *StatusPageManager, lost func()) *Coordinator {
	c := &Coordinator{
		cfg:           cfg,
		dryRun:        dryRun,
		statusManager: sm,
		lost:          lost,
		attachQueue:   make(chan AttachPayload, 100),
		queued:        make(map[int64]AttachPayload),
		settle:        500 * time.Millisecond,
		http:          &http.Client{Timeout: 5 * time.Second},
	}

	switch {
	case cfg.CoordinatorMode == "server":
		go c.startServer()
		go c.processQueue()
	case cfg.CoordinatorURL == "":
		slog.Info("No KUMA_COORDINATOR_URL set, managing status pages locally")
		go c.processQueue()
	}

	return c
}

// local reports whether this instance processes the queue itself.
func (c *Coordinator) local() bool {
	return c.cfg.CoordinatorMode == "server" || c.cfg.CoordinatorURL == ""
}

// processQueue ensures only ONE status page update happens at a time
func (c *Coordinator) processQueue() {
	for payload := range c.attachQueue {
		c.process(payload)
	}
}

// process applies one attach request to the current connection, letting Kuma settle after a
// change.
func (c *Coordinator) process(payload AttachPayload) {
	slog.Debug("Coordinator processing queued attach request", "monitor", payload.MonitorName)
	sm := c.statusManager()
	if sm == nil {
		slog.Debug("Not connected to Uptime Kuma, dropping attach request until next cycle", "monitor", payload.MonitorName)
		c.forget(payload.MonitorID)
		return
	}
	changed, err := sm.ProcessStatusPages(context.Background(), payload.MonitorID, payload.MonitorName, payload.Hosts, payload.Labels)
	if err != nil {
		slog.Error("Failed to update status pages", "monitor", payload.MonitorName, "error", err)
		c.forget(payload.MonitorID)
		if errors.Is(err, kumaClient.ErrConnectionLost) {
			c.lost()
		}
	}
	if changed {
		time.Sleep(c.settle)
	}
}

func (c *Coordinator) forget(monitorID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.queued, monitorID)
}

// forgetAll makes every monitor's next request go through again, so a resync re-checks
// placements changed in Kuma meanwhile (e.g. by hand).
func (c *Coordinator) forgetAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.queued)
}

// enqueue adds a request without blocking, unless the same one was already accepted. Every
// sync cycle re-sends its requests, so one dropped while the queue is full is retried on the
// next cycle.
func (c *Coordinator) enqueue(payload AttachPayload) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if last, ok := c.queued[payload.MonitorID]; ok && reflect.DeepEqual(last, payload) {
		return true
	}
	select {
	case c.attachQueue <- payload:
		c.queued[payload.MonitorID] = payload
		return true
	default:
		slog.Warn("Coordinator queue full, dropping attach request until next cycle", "monitor", payload.MonitorName)
		return false
	}
}

func (c *Coordinator) handleAttach(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if c.cfg.CoordinatorToken == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+c.cfg.CoordinatorToken)) != 1 {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	var payload AttachPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAttachBody)).Decode(&payload); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	if !c.enqueue(payload) {
		http.Error(w, "Queue full", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// maxAttachBody caps a request: a real one is a few hundred bytes.
const maxAttachBody = 64 << 10

func (c *Coordinator) startServer() {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/kuma/attach", c.handleAttach)
	srv := &http.Server{
		Addr:              ":" + c.cfg.CoordinatorPort,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}

	slog.Info("Starting Kuma Coordinator Master API", "port", c.cfg.CoordinatorPort)
	if err := srv.ListenAndServe(); err != nil {
		slog.Error("Coordinator server failed", "error", err)
	}
}

func (c *Coordinator) RequestAttach(payload AttachPayload) {
	if c.local() {
		c.enqueue(payload)
		return
	}

	// Client mode: send the request to the server
	url := c.cfg.CoordinatorURL + "/api/kuma/attach"
	if c.dryRun { // the server would apply it, dry run or not
		slog.Info("[DRY RUN] Would send status page attach request to the coordinator server", "url", url,
			"monitor", payload.MonitorName, "monitor_id", payload.MonitorID)
		return
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		slog.Error("Invalid KUMA_COORDINATOR_URL", "url", url, "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.cfg.CoordinatorToken)
	resp, err := c.http.Do(req)
	if err != nil {
		slog.Error("Client failed to reach Coordinator Server", "url", url, "error", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusAccepted {
		slog.Warn("Coordinator Server rejected request", "status", resp.StatusCode)
		return
	}
	slog.Debug("Delegated status page attachment to Server", "monitor", payload.MonitorName)
}
