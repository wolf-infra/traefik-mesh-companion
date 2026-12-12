package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// freeAddr returns a ":port" that was free a moment ago.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return ":" + strings.Split(l.Addr().String(), ":")[1]
}

// startServer runs a health server on a free port until the test ends.
func startServer(t *testing.T, healthy *atomic.Bool) (*Server, string) {
	t.Helper()
	addr := freeAddr(t)
	srv := NewServer(addr, discard, "1.0.0-test", healthy)
	done := make(chan error, 1)
	go func() { done <- srv.Start() }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if conn, err := net.Dial("tcp", "127.0.0.1"+addr); err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("health server did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Cleanup(func() {
		_ = srv.Stop(context.Background())
		if err := <-done; err != nil {
			t.Errorf("Start() after Stop = %v, want nil", err)
		}
	})
	return srv, addr
}

func TestCheckURL(t *testing.T) {
	for addr, want := range map[string]string{
		":9999": "http://127.0.0.1:9999/health",
		":1":    "http://127.0.0.1:1/health",
	} {
		if got := CheckURL(addr); got != want {
			t.Errorf("CheckURL(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestHandler(t *testing.T) {
	tests := []struct {
		healthy    bool
		wantStatus int
		wantBody   string
	}{
		{true, http.StatusOK, "healthy"},
		{false, http.StatusServiceUnavailable, "unhealthy"},
	}
	for _, tc := range tests {
		var healthy atomic.Bool
		healthy.Store(tc.healthy)
		srv := NewServer(":0", discard, "1.2.3", &healthy)

		rec := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Path, nil))

		if rec.Code != tc.wantStatus {
			t.Errorf("healthy=%v: status = %d, want %d", tc.healthy, rec.Code, tc.wantStatus)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"status": tc.wantBody, "service": "traefik-mesh-companion", "version": "1.2.3"}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("healthy=%v: body[%s] = %q, want %q", tc.healthy, k, body[k], v)
			}
		}
	}

	t.Run("other paths are not found", func(t *testing.T) {
		var healthy atomic.Bool
		rec := httptest.NewRecorder()
		NewServer(":0", discard, "v", &healthy).httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})
}

func TestServerLifecycle(t *testing.T) {
	var healthy atomic.Bool
	srv, addr := startServer(t, &healthy)
	url := CheckURL(addr)

	if err := Check(url); err == nil || !strings.Contains(err.Error(), "unexpected status: 503") {
		t.Errorf("unhealthy: Check() = %v, want a 503 error", err)
	}
	healthy.Store(true)
	if err := Check(url); err != nil {
		t.Errorf("healthy: Check() = %v", err)
	}
	healthy.Store(false)
	if err := Check(url); err == nil {
		t.Error("the flag is read on every request: Check() should fail again")
	}

	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() = %v", err)
	}
	if err := Check(url); err == nil || !strings.Contains(err.Error(), "failed to connect") {
		t.Errorf("stopped: Check() = %v, want a connection error", err)
	}
}

func TestStartFailsWhenTheAddressIsTaken(t *testing.T) {
	var healthy atomic.Bool
	_, addr := startServer(t, &healthy)
	if err := NewServer(addr, discard, "v", &healthy).Start(); err == nil {
		t.Error("Start() on a taken address = nil, want error")
	}
}

func TestCheck(t *testing.T) {
	statuses := []int{http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusInternalServerError}
	for _, status := range statuses {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		err := Check(srv.URL)
		srv.Close()
		if (status == http.StatusOK) != (err == nil) {
			t.Errorf("status %d: Check() = %v", status, err)
		}
	}

	t.Run("unreachable", func(t *testing.T) {
		if err := Check(CheckURL(freeAddr(t))); err == nil {
			t.Error("Check() = nil, want error")
		}
	})
	t.Run("invalid URL", func(t *testing.T) {
		if err := Check("http://bad\x7f"); err == nil {
			t.Error("Check() = nil, want error")
		}
	})
}

// brokenWriter fails every write, like a client that hung up.
type brokenWriter struct{ httptest.ResponseRecorder }

func (*brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestHandlerSurvivesAFailedWrite(t *testing.T) {
	var healthy atomic.Bool
	w := &brokenWriter{*httptest.NewRecorder()}
	NewServer(":0", discard, "v", &healthy).httpServer.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, Path, nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 even when the body cannot be written", w.Code)
	}
}
