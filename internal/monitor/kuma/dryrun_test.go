package kuma

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// writeCalls are the kumaAPI methods that change state in Kuma.
var writeCalls = []string{"CreateMonitor", "CreateTag", "AddMonitorTag", "AddStatusPage", "SaveStatusPage"}

// writes returns the write calls f received, in order.
func (f *fakeKuma) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if slices.Contains(writeCalls, c) {
			out = append(out, c)
		}
	}
	return out
}

// DRY_RUN promises "No remote state will be altered": every write path must stay read-only.
func TestDryRunNeverWritesToKuma(t *testing.T) {
	web := enabled("web", "Host(`web.example.com`)")

	t.Run("global status page domain at sync", func(t *testing.T) {
		f := newFakeKuma()
		cfg := baseConfig()
		cfg.GlobalStatusPageSlug, cfg.GlobalStatusPageDomain = "status", "status.example.com"
		c := connectedClient(t, f, cfg, true)
		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		if w := f.writes(); len(w) != 0 {
			t.Errorf("dry run wrote to Kuma: %v", w)
		}
	})

	t.Run("status_page_binding label", func(t *testing.T) {
		f := newFakeKuma()
		c := connectedClient(t, f, baseConfig(), true)
		bound := svc("web", map[string]string{
			"traefik.http.routers.web.rule": "Host(`status.example.com`)",
			"mesh.kuma.status_page_binding": "status",
		})
		if err := c.Process([]core.Service{bound}); err != nil {
			t.Fatal(err)
		}
		if w := f.writes(); len(w) != 0 {
			t.Errorf("dry run wrote to Kuma: %v", w)
		}
	})

	t.Run("tags on an existing monitor", func(t *testing.T) {
		f := newFakeKuma()
		f.addMonitor("web (web)", "https://web.example.com")
		cfg := baseConfig()
		cfg.DefaultTags = []string{"managed"}
		c := connectedClient(t, f, cfg, true)
		tagged := enabled("web", "Host(`web.example.com`)", "mesh.kuma.tags", "roma")
		if err := c.Process([]core.Service{tagged}); err != nil {
			t.Fatal(err)
		}
		if w := f.writes(); len(w) != 0 {
			t.Errorf("dry run wrote to Kuma: %v", w)
		}
	})

	t.Run("existing monitor added to a status page (local coordinator)", func(t *testing.T) {
		f := newFakeKuma()
		f.addMonitor("web (web)", "https://web.example.com")
		cfg := baseConfig()
		cfg.GlobalStatusPageSlug = "status" // missing page: also exercises page creation
		c := connectedClient(t, f, cfg, true)
		if err := c.Process([]core.Service{enabled("web", "Host(`web.example.com`)", "mesh.kuma.pages", "home:Apps")}); err != nil {
			t.Fatal(err)
		}
		drain(c)
		if w := f.writes(); len(w) != 0 {
			t.Errorf("dry run wrote to Kuma: %v", w)
		}
	})

	t.Run("coordinator server applies a client's attach request", func(t *testing.T) {
		f := newFakeKuma()
		cfg := baseConfig() // server mode
		cfg.CoordinatorToken = "s3cret"
		c := connectedClient(t, f, cfg, true)
		req := httptest.NewRequest(http.MethodPost, "/api/kuma/attach",
			strings.NewReader(`{"monitor_id":7,"monitor_name":"m","labels":{"mesh.kuma.pages":"home:Apps"}}`))
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		c.coordinator.handleAttach(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("handleAttach status = %d", rec.Code)
		}
		drain(c)
		if w := f.writes(); len(w) != 0 {
			t.Errorf("dry-run server wrote to Kuma: %v", w)
		}
	})

	t.Run("coordinator client forwards an attach request to the server", func(t *testing.T) {
		var forwarded atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			forwarded.Add(1)
			w.WriteHeader(http.StatusAccepted)
		}))
		defer srv.Close()

		f := newFakeKuma()
		f.addMonitor("web (web)", "https://web.example.com")
		cfg := baseConfig()
		cfg.CoordinatorMode, cfg.CoordinatorURL, cfg.CoordinatorToken = "client", srv.URL, "s3cret"
		c := connectedClient(t, f, cfg, true)
		c.coordinator.http = srv.Client()
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if n := forwarded.Load(); n != 0 {
			t.Errorf("dry-run client sent %d attach request(s) to the coordinator server (which applies them)", n)
		}
	})

	t.Run("KUMA_AUTOSETUP creates the first user", func(t *testing.T) {
		old := newKumaClient
		t.Cleanup(func() { newKumaClient = old })
		logs := captureLogs(t)
		var setups atomic.Int32
		newKumaClient = func(ctx context.Context, url, u, p string, opts ...kumaClient.Option) (*kumaClient.Client, error) {
			if len(opts) == 2 { // connect timeout + WithAutosetup
				setups.Add(1)
				return fakeKumaConstructor(ctx, url, u, p, opts...)
			}
			return nil, errors.New("server does require setup, but autosetup is disabled")
		}
		cfg := baseConfig()
		cfg.URL, cfg.CoordinatorMode, cfg.Autosetup = "http://127.0.0.1:1", "client", true
		c := newClient(cfg, core.NewExecutor(true))
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.connecting })
		if n := setups.Load(); n != 0 {
			t.Errorf("dry run dialed with WithAutosetup %d time(s): the first admin user was created", n)
		}
		// It previews a fresh Kuma, and says so once, not every sync.
		for range 3 {
			if err := c.SyncState(); err != nil {
				t.Fatal(err)
			}
			if err := c.Process([]core.Service{enabled("web", "Host(`web.example.com`)")}); err != nil {
				t.Fatal(err)
			}
			drain(c)
		}
		if n := strings.Count(logs.String(), "[DRY RUN] Would create Uptime Kuma's first user"); n != 1 {
			t.Errorf("first-user line logged %d times, want 1:\n%s", n, logs.String())
		}
		if n := strings.Count(logs.String(), `msg="[DRY RUN] Would create Uptime Kuma monitor" name="web (web)"`); n != 1 {
			t.Errorf("monitor preview logged %d times, want 1:\n%s", n, logs.String())
		}
		if strings.Contains(logs.String(), "level=WARN") {
			t.Errorf("dry run against a fresh Kuma warned:\n%s", logs.String())
		}
	})
}

// captureLogs sends the default logger's output, debug included, to the returned buffer.
func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	logs := &lockedBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return logs
}

// Dry run reports each would-be write once at INFO, and its own would-be changes (a page it
// would create, a domain it would add) neither fail nor come back on later cycles.
func TestDryRunReportsEachWriteOnce(t *testing.T) {
	logs := captureLogs(t)
	f := newFakeKuma()
	f.addMonitor("web (web)", "https://web.example.com")
	cfg := baseConfig()
	cfg.GlobalStatusPageSlug, cfg.GlobalStatusPageDomain = "status", "status.example.com"
	cfg.DefaultTags = []string{"managed"}
	c := connectedClient(t, f, cfg, true)
	services := []core.Service{
		enabled("web", "Host(`web.example.com`)", "mesh.kuma.pages", "home:Apps"),
		enabled("app", "Host(`app.example.com`)"),
		svc("docs", map[string]string{
			"traefik.http.routers.docs.rule": "Host(`docs.example.com`)",
			"mesh.kuma.status_page_binding":  "docs",
		}),
	}
	cycle := func() {
		t.Helper()
		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		if err := c.Process(services); err != nil {
			t.Fatal(err)
		}
		drain(c)
	}

	cycle()
	first := logs.String()
	for _, want := range []string{
		`msg="[DRY RUN] Would create status page" slug=status`,
		`msg="[DRY RUN] Would create status page" slug=home`,
		`msg="[DRY RUN] Would create status page" slug=docs`,
		`msg="[DRY RUN] Would save status page" slug=status domains=[status.example.com]`,
		`msg="[DRY RUN] Would save status page" slug=docs domains=[docs.example.com]`,
		`msg="[DRY RUN] Would create Uptime Kuma tag" tag=managed`,
		`msg="[DRY RUN] Would create Uptime Kuma monitor" name="app (app)"`,
	} {
		if !strings.Contains(first, want) {
			t.Errorf("first cycle did not log %s\n%s", want, first)
		}
	}

	cycle()
	later := strings.TrimPrefix(logs.String(), first)
	for _, bad := range []string{"[DRY RUN]", "level=WARN", "level=ERROR"} {
		if strings.Contains(later, bad) {
			t.Errorf("second cycle logged %q again:\n%s", bad, later)
		}
	}
	if w := f.writes(); len(w) != 0 {
		t.Errorf("dry run wrote to Kuma: %v", w)
	}
}

// lockedBuffer is a bytes.Buffer safe to write from the background connect goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Startup runs newClient, then main's SyncState, then the watcher's first Process. With Kuma
// unreachable (a fast "connection refused"), the connection warning should appear once.
func TestUnreachableKumaWarnsOnceAtStartup(t *testing.T) {
	logs := captureLogs(t)

	old := newKumaClient
	t.Cleanup(func() { newKumaClient = old })
	newKumaClient = func(context.Context, string, string, string, ...kumaClient.Option) (*kumaClient.Client, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}

	cfg := baseConfig()
	cfg.CoordinatorMode = "client"
	c := newClient(cfg, core.NewExecutor(false))
	idle := func() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.connecting }
	waitFor(t, idle)
	if err := c.SyncState(); err != nil { // buildProcessors in main.go
		t.Fatal(err)
	}
	waitFor(t, idle)
	if err := c.Process(nil); err != nil { // the watcher's first SyncAll
		t.Fatal(err)
	}
	waitFor(t, idle)

	const warning = "Background Uptime Kuma connection failed"
	if n := strings.Count(logs.String(), warning); n != 1 {
		t.Errorf("%q logged %d times at startup, want 1:\n%s", warning, n, logs.String())
	}
}

// A failure streak warns once; repeats log at debug, and the recovery says so.
func TestConnectionFailureStreakWarnsOnce(t *testing.T) {
	logs := captureLogs(t)
	old := redialDelay
	redialDelay = 0
	t.Cleanup(func() { redialDelay = old })

	f := newFakeKuma()
	var attempts atomic.Int32
	c := &Client{cfg: baseConfig(), tracked: map[string]int64{}}
	c.dial = func(context.Context, string, string, string) (kumaAPI, error) {
		if attempts.Add(1) <= 3 {
			return nil, errInjected
		}
		return f, nil
	}
	waitFor(t, func() bool { return c.ensureConnected() == nil })

	out := logs.String()
	if n := strings.Count(out, `level=WARN msg="Background Uptime Kuma connection failed`); n != 1 {
		t.Errorf("warnings = %d, want 1:\n%s", n, out)
	}
	if n := strings.Count(out, `level=DEBUG msg="Background Uptime Kuma connection failed`); n != 2 {
		t.Errorf("debug repeats = %d, want 2:\n%s", n, out)
	}
	if !strings.Contains(out, `level=INFO msg="Reconnected to Uptime Kuma"`) {
		t.Errorf("recovery not logged:\n%s", out)
	}
}
