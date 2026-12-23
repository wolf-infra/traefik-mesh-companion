package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Claim 3: on shutdown, run must wait for an in-flight sync instead of returning (and os.Exit-ing)
// mid-Process.
func TestRepro_RunWaitsForInFlightSync(t *testing.T) {
	// Fake Docker daemon: no containers, event stream hangs until the client goes away.
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("Api-Version", "1.44")
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			_, _ = w.Write([]byte("[]"))
		case strings.HasSuffix(r.URL.Path, "/events"):
			<-r.Context().Done()
		}
	}))
	defer docker.Close()

	// Fake NetBird: zone listing answers; the records listing (inside Process) blocks until released.
	inSync, release := make(chan struct{}), make(chan struct{})
	netbird := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/records") {
			close(inSync)
			<-release
			_, _ = w.Write([]byte("[]"))
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{{"id": "z1", "name": "example.com"}})
	}))
	defer netbird.Close()
	defer close(release)

	setEnv(t, map[string]string{
		"DRY_RUN": "true", "LOG_LEVEL": "error", "SYNC_INTERVAL": "1h", "INTERNAL_CLEANUP": "true",
		"NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "10.0.0.1", "NETBIRD_API_URL": netbird.URL,
	})
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(docker.URL, "http://"))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- run(ctx, nil, freeAddr(t)) }()

	select {
	case <-inSync:
	case <-time.After(5 * time.Second):
		t.Fatal("sync never reached NetBird")
	}
	cancel() // SIGTERM while Process is mid-flight
	select {
	case <-done:
		t.Fatal("run returned while a sync was still in flight: os.Exit would cut it off")
	case <-time.After(300 * time.Millisecond):
	}
}
