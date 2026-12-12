package kuma

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func attachFor(id int64) AttachPayload {
	return AttachPayload{MonitorID: id, MonitorName: "m", Labels: map[string]string{"mesh.kuma.pages": "home:Apps"}}
}

func TestNewCoordinatorDefaults(t *testing.T) {
	cfg := baseConfig()
	cfg.CoordinatorMode = "client"
	cfg.CoordinatorURL = "http://server:8081"
	c := NewCoordinator(cfg, nil)
	if cap(c.attachQueue) != 100 || c.settle != 500*time.Millisecond || c.http == nil {
		t.Errorf("coordinator defaults: queue=%d settle=%v http=%v", cap(c.attachQueue), c.settle, c.http)
	}
	if c.local() {
		t.Error("a client with a server URL must not process locally")
	}
}

func TestCoordinatorProcessesLocally(t *testing.T) {
	tests := []struct {
		name string
		mode string
		url  string
	}{
		{"server mode", "server", ""},
		{"client without a server URL runs standalone", "client", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeKuma()
			cfg := baseConfig()
			cfg.CoordinatorMode, cfg.CoordinatorURL = tc.mode, tc.url
			c := NewCoordinator(cfg, NewStatusPageManager(f, cfg))
			if !c.local() {
				t.Fatal("local() = false")
			}
			c.RequestAttach(attachFor(5))
			waitFor(t, func() bool { return reflect.DeepEqual(f.layout("home"), []string{"Apps: 5"}) })
		})
	}
}

func TestStartServerFailsOnABadPort(t *testing.T) {
	cfg := baseConfig()
	cfg.CoordinatorPort = "not-a-port"
	done := make(chan struct{})
	go func() { (&Coordinator{cfg: cfg}).startServer(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("startServer should return when it cannot listen")
	}
}

func TestHandleAttach(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		body       string
		queueFull  bool
		wantStatus int
		wantQueued int
	}{
		{"accepts a valid request", http.MethodPost, `{"monitor_id": 7, "monitor_name": "web"}`, false, http.StatusAccepted, 1},
		{"rejects other methods", http.MethodGet, "", false, http.StatusMethodNotAllowed, 0},
		{"rejects malformed JSON", http.MethodPost, `{nope`, false, http.StatusBadRequest, 0},
		{"reports a full queue", http.MethodPost, `{"monitor_id": 7}`, true, http.StatusServiceUnavailable, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &Coordinator{cfg: baseConfig(), attachQueue: make(chan AttachPayload, 1)}
			if tc.queueFull {
				c.attachQueue <- AttachPayload{}
			}
			rec := httptest.NewRecorder()
			c.handleAttach(rec, httptest.NewRequest(tc.method, "/api/kuma/attach", strings.NewReader(tc.body)))
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if len(c.attachQueue) != tc.wantQueued {
				t.Errorf("queued = %d, want %d", len(c.attachQueue), tc.wantQueued)
			}
		})
	}
}

func TestEnqueueDropsWhenFull(t *testing.T) {
	c := &Coordinator{attachQueue: make(chan AttachPayload, 1)}
	if !c.enqueue(attachFor(1)) {
		t.Fatal("first enqueue should succeed")
	}
	if c.enqueue(attachFor(2)) {
		t.Error("enqueue on a full queue should drop and return false")
	}
}

func TestRequestAttachForwardsToTheServer(t *testing.T) {
	var mu sync.Mutex
	var received []AttachPayload
	status := http.StatusAccepted
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p AttachPayload
		_ = json.NewDecoder(r.Body).Decode(&p)
		mu.Lock()
		received = append(received, p)
		mu.Unlock()
		if r.URL.Path != "/api/kuma/attach" || r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	cfg := baseConfig()
	cfg.CoordinatorMode, cfg.CoordinatorURL = "client", srv.URL
	c := &Coordinator{cfg: cfg, attachQueue: make(chan AttachPayload, 1), http: srv.Client()}

	c.RequestAttach(attachFor(9)) // accepted
	status = http.StatusServiceUnavailable
	c.RequestAttach(attachFor(10)) // rejected: logged, not queued locally

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 2 || received[0].MonitorID != 9 || received[1].MonitorID != 10 {
		t.Errorf("server received %+v", received)
	}
	if len(c.attachQueue) != 0 {
		t.Error("a client must not queue locally")
	}
}

func TestRequestAttachServerUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	cfg := baseConfig()
	cfg.CoordinatorMode, cfg.CoordinatorURL = "client", srv.URL
	c := &Coordinator{cfg: cfg, attachQueue: make(chan AttachPayload, 1), http: srv.Client()}
	c.RequestAttach(attachFor(1)) // must not panic or block
	if len(c.attachQueue) != 0 {
		t.Error("a failed forward must not fall back to the local queue")
	}
}
