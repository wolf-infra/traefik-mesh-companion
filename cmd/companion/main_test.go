package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/server"
)

// appEnv lists every variable run() reads, so each test starts from a clean slate.
var appEnv = []string{
	"LOG_LEVEL", "DRY_RUN", "SYNC_INTERVAL", "DNS_RESYNC_INTERVAL", "DNS_OWNER", "WATCHER", "MONITOR_PROVIDER",
	"INTERNAL_PROVIDER", "INTERNAL_FILTER_LABEL", "INTERNAL_FILTER", "INTERNAL_CLEANUP",
	"EXTERNAL_PROVIDER", "EXTERNAL_FILTER_LABEL", "EXTERNAL_FILTER", "EXTERNAL_CLEANUP",
	"NETBIRD_API_TOKEN", "NETBIRD_TARGET_IP", "NETBIRD_API_URL",
	"CLOUDFLARE_API_TOKEN", "CLOUDFLARE_TARGET_DOMAIN",
	"GATUS_BRIDGE_URL", "GATUS_API_KEY", "GATUS_AUTO_ENABLE", "GATUS_OWNER",
	"KUMA_URL", "KUMA_USERNAME", "KUMA_PASSWORD", "KUMA_AUTO_ENABLE", "KUMA_AUTOSETUP",
	"KUMA_COORDINATOR_MODE", "KUMA_COORDINATOR_URL", "KUMA_COORDINATOR_PORT", "KUMA_COORDINATOR_TOKEN",
	"KUMA_GLOBAL_STATUS_PAGE", "KUMA_GLOBAL_STATUS_PAGE_DOMAIN", "KUMA_DEFAULT_TAGS",
	"KUMA_DEFAULT_INTERVAL", "KUMA_DEFAULT_MAX_RETRIES", "KUMA_DEFAULT_RETRY_INTERVAL",
	"KUMA_DEFAULT_MAX_REDIRECTS", "KUMA_DEFAULT_ACCEPTED_STATUS_CODES",
	"KUBERNETES_SERVICE_HOST", "KUBERNETES_SERVICE_PORT",
}

func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range appEnv {
		t.Setenv(k, env[k])
	}
	// Keep slog quiet and restore the default logger afterwards.
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
}

// fakeNetBird answers the zone listing NetBird.Init needs.
func fakeNetBird(t *testing.T, status int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode([]map[string]string{{"id": "z1", "name": "example.com"}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func fakeGatus(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return ":" + strings.Split(l.Addr().String(), ":")[1]
}

func TestSetupLogger(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })

	tests := []struct {
		level   string
		lowest  slog.Level // lowest enabled level
		enabled []slog.Level
	}{
		{"debug", slog.LevelDebug, nil},
		{"DEBUG", slog.LevelDebug, nil},
		{"info", slog.LevelInfo, nil},
		{"warn", slog.LevelWarn, nil},
		{"warning", slog.LevelWarn, nil},
		{"error", slog.LevelError, nil},
		{"", slog.LevelInfo, nil},
	}
	ctx := context.Background()
	for _, tc := range tests {
		if err := setupLogger(tc.level); err != nil {
			t.Errorf("%q: %v", tc.level, err)
		}
		l := slog.Default()
		if !l.Enabled(ctx, tc.lowest) {
			t.Errorf("%q: level %v should be enabled", tc.level, tc.lowest)
		}
		if l.Enabled(ctx, tc.lowest-1) {
			t.Errorf("%q: level %v should be disabled", tc.level, tc.lowest-1)
		}
	}

	// An unknown level is an error, with the logger left at info to report it.
	err := setupLogger("verbose")
	if want := `unknown LOG_LEVEL "verbose" (expected debug, info, warn or error)`; err == nil || err.Error() != want {
		t.Errorf("verbose: err = %v, want %q", err, want)
	}
	if l := slog.Default(); !l.Enabled(ctx, slog.LevelInfo) || l.Enabled(ctx, slog.LevelDebug) {
		t.Error("verbose: logger should be left at info")
	}
}

func TestNewSource(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	if src, err := newSource("docker"); err != nil || src == nil {
		t.Errorf("docker: %v, %v", src, err)
	}
	if _, err := newSource("kubernetes"); err == nil {
		t.Error("kubernetes outside a cluster should fail")
	}
	for _, name := range []string{"", "podman", "Docker"} {
		if _, err := newSource(name); err == nil || !strings.Contains(err.Error(), "unknown WATCHER") {
			t.Errorf("%q: err = %v, want unknown WATCHER", name, err)
		}
	}
}

func TestBuildProcessors(t *testing.T) {
	nbOK := func(t *testing.T) map[string]string {
		return map[string]string{
			"INTERNAL_PROVIDER": "netbird", "NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "10.0.0.1",
			"NETBIRD_API_URL": fakeNetBird(t, http.StatusOK),
		}
	}
	tests := []struct {
		name      string
		env       func(t *testing.T) map[string]string
		wantNames []string
		wantErr   string // substring of the error; "" means no error
	}{
		{"everything off", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none"}
		}, nil, ""},
		{"NetBird configured", nbOK, []string{"NetBird"}, ""},
		{"NetBird selected but not configured is an error", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "netbird", "NETBIRD_TARGET_IP": "10.0.0.1"}
		}, nil, "NETBIRD_API_TOKEN"},
		{"NetBird that cannot initialize is an error", func(t *testing.T) map[string]string {
			env := nbOK(t)
			env["NETBIRD_API_URL"] = fakeNetBird(t, http.StatusUnauthorized)
			return env
		}, nil, "netbird"},
		{"NetBird with a non-IPv4 target is an error", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "netbird", "NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "fd00::1"}
		}, nil, `netbird: NETBIRD_TARGET_IP="fd00::1" is not an IPv4 address`},
		{"Cloudflare selected but not configured is an error", func(*testing.T) map[string]string {
			// A misspelled token variable leaves CLOUDFLARE_API_TOKEN unset.
			return map[string]string{"EXTERNAL_PROVIDER": "cloudflare", "CLOUDFLARE_TARGET_DOMAIN": "tunnel.example.net"}
		}, nil, "CLOUDFLARE_API_TOKEN"},
		{"Cloudflare that cannot initialize is an error", func(*testing.T) map[string]string {
			// A token that is not a valid header value fails locally, before any network call.
			return map[string]string{"INTERNAL_PROVIDER": "none", "EXTERNAL_PROVIDER": "cloudflare",
				"CLOUDFLARE_API_TOKEN": "bad\ntoken", "CLOUDFLARE_TARGET_DOMAIN": "tunnel.example.net"}
		}, nil, "cloudflare"},
		{"Gatus configured", func(t *testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none", "MONITOR_PROVIDER": "gatus", "GATUS_BRIDGE_URL": fakeGatus(t)}
		}, []string{"Gatus Bridge"}, ""},
		{"Gatus whose first sync fails is kept", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none", "MONITOR_PROVIDER": "gatus", "GATUS_BRIDGE_URL": "http://127.0.0.1:1"}
		}, []string{"Gatus Bridge"}, ""},
		{"Gatus selected but not configured is an error", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none", "MONITOR_PROVIDER": "gatus"}
		}, nil, "gatus: GATUS_BRIDGE_URL must be set"},
		{"Kuma configured", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none", "MONITOR_PROVIDER": "kuma",
				"KUMA_URL": "http://127.0.0.1:1", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p", "KUMA_COORDINATOR_URL": "http://127.0.0.1:1", "KUMA_COORDINATOR_TOKEN": "t"}
		}, []string{"Uptime Kuma"}, ""},
		{"Kuma remote client without a coordinator token fails", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none", "MONITOR_PROVIDER": "kuma",
				"KUMA_URL": "http://127.0.0.1:1", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p", "KUMA_COORDINATOR_URL": "http://127.0.0.1:1"}
		}, nil, "KUMA_COORDINATOR_TOKEN"},
		{"Kuma selected but not configured is an error", func(*testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "none", "MONITOR_PROVIDER": "kuma"}
		}, nil, "kuma: KUMA_URL, KUMA_USERNAME and KUMA_PASSWORD must all be set"},
		{"several processors in order", func(t *testing.T) map[string]string {
			env := nbOK(t)
			env["MONITOR_PROVIDER"] = "gatus"
			env["GATUS_BRIDGE_URL"] = fakeGatus(t)
			return env
		}, []string{"NetBird", "Gatus Bridge"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, tc.env(t))
			cfg, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			procs, err := buildProcessors(cfg, core.NewExecutor(true))
			if (err != nil) != (tc.wantErr != "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			var names []string
			for _, p := range procs {
				names = append(names, p.Name())
			}
			if strings.Join(names, ",") != strings.Join(tc.wantNames, ",") {
				t.Errorf("processors = %v, want %v", names, tc.wantNames)
			}
		})
	}
}

func TestRunHealthFlag(t *testing.T) {
	setEnv(t, nil)
	var healthy atomic.Bool
	healthy.Store(true)
	addr := freeAddr(t)
	srv := server.NewServer(addr, slog.Default(), "test", &healthy)
	go func() { _ = srv.Start() }()
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	waitFor(t, func() bool { return server.Check(server.CheckURL(addr)) == nil })

	if code := run(context.Background(), []string{"-health"}, addr); code != 0 {
		t.Errorf("healthy: exit %d, want 0", code)
	}
	healthy.Store(false)
	if code := run(context.Background(), []string{"-health"}, addr); code != 1 {
		t.Errorf("unhealthy: exit %d, want 1", code)
	}
	if code := run(context.Background(), []string{"-health"}, freeAddr(t)); code != 1 {
		t.Errorf("nothing listening: exit %d, want 1", code)
	}
	if code := run(context.Background(), []string{"-nope"}, addr); code != 2 {
		t.Errorf("unknown flag: exit %d, want 2", code)
	}
}

func TestRunExitsOnStartupErrors(t *testing.T) {
	tests := []struct {
		name string
		env  func(t *testing.T) map[string]string
	}{
		{"unknown log level", func(*testing.T) map[string]string { return map[string]string{"LOG_LEVEL": "verbose"} }},
		{"unknown provider", func(*testing.T) map[string]string { return map[string]string{"INTERNAL_PROVIDER": "adguard"} }},
		{"unreadable boolean", func(*testing.T) map[string]string { return map[string]string{"INTERNAL_CLEANUP": "yes"} }},
		{"unreadable duration", func(*testing.T) map[string]string { return map[string]string{"SYNC_INTERVAL": "60"} }},
		{"unknown watcher", func(*testing.T) map[string]string { return map[string]string{"WATCHER": "podman"} }},
		{"kubernetes outside a cluster", func(*testing.T) map[string]string { return map[string]string{"WATCHER": "kubernetes"} }},
		{"no processors", func(*testing.T) map[string]string { return map[string]string{"INTERNAL_PROVIDER": "none"} }},
		{"a processor fails to initialize", func(t *testing.T) map[string]string {
			return map[string]string{"INTERNAL_PROVIDER": "netbird", "NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "10.0.0.1", "NETBIRD_API_URL": fakeNetBird(t, 500)}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, tc.env(t))
			if code := run(context.Background(), nil, freeAddr(t)); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
		})
	}
}

func TestRunServesHealthAndShutsDown(t *testing.T) {
	setEnv(t, map[string]string{
		"DRY_RUN": "true", "LOG_LEVEL": "error", "SYNC_INTERVAL": "1h",
		"INTERNAL_PROVIDER": "netbird", "NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "10.0.0.1", "NETBIRD_API_URL": fakeNetBird(t, 200),
	})
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- run(ctx, nil, addr) }()

	// The health endpoint answers (healthy or not, depending on whether Docker is reachable).
	waitFor(t, func() bool {
		resp, err := http.Get(server.CheckURL(addr))
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	})

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d, want 0", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after cancellation")
	}
	if err := server.Check(server.CheckURL(addr)); err == nil {
		t.Error("health server still answering after shutdown")
	}
}

func TestRunSurvivesAHealthPortConflict(t *testing.T) {
	setEnv(t, map[string]string{
		"LOG_LEVEL": "error", "SYNC_INTERVAL": "1h",
		"INTERNAL_PROVIDER": "netbird", "NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "10.0.0.1", "NETBIRD_API_URL": fakeNetBird(t, 200),
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	addr := ":" + strings.Split(l.Addr().String(), ":")[1]

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if code := run(ctx, nil, addr); code != 0 {
		t.Errorf("exit %d, want 0: a health server failure is logged, not fatal", code)
	}
}

func TestRunWaitsForAnInFlightSync(t *testing.T) {
	// Fake Docker daemon: no containers, the event stream hangs until the client goes away.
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

	// Fake NetBird: the zone listing answers; the records listing (inside Process) blocks until released.
	var once sync.Once
	inSync, release := make(chan struct{}), make(chan struct{})
	netbird := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/records") {
			once.Do(func() { close(inSync) })
			<-release
			_, _ = w.Write([]byte("[]"))
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]string{{"id": "z1", "name": "example.com"}})
	}))
	defer netbird.Close()
	free := sync.OnceFunc(func() { close(release) })
	defer free() // before netbird.Close, which waits for the blocked handler

	setEnv(t, map[string]string{
		"DRY_RUN": "true", "LOG_LEVEL": "error", "SYNC_INTERVAL": "1h", "INTERNAL_CLEANUP": "true",
		"INTERNAL_PROVIDER": "netbird", "NETBIRD_API_TOKEN": "t", "NETBIRD_TARGET_IP": "10.0.0.1", "NETBIRD_API_URL": netbird.URL,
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
	free()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return once the sync finished")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
