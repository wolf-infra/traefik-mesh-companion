package kuma

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

func svc(name string, labels map[string]string) core.Service {
	return traefik.ServiceFromLabels(name, labels)
}

func enabled(name, rule string, extra ...string) core.Service {
	labels := map[string]string{"traefik.http.routers." + name + ".rule": rule, "mesh.kuma.enable": "true"}
	for i := 0; i+1 < len(extra); i += 2 {
		labels[extra[i]] = extra[i+1]
	}
	return svc(name, labels)
}

func TestNew(t *testing.T) {
	t.Run("missing config is an error", func(t *testing.T) {
		setEnv(t, nil)
		if c, err := New(nil); c != nil || err == nil {
			t.Errorf("New() = %+v, %v; want an error", c, err)
		}
	})
	t.Run("valid config starts connecting in the background", func(t *testing.T) {
		shortConnectTimeout(t)
		// Nothing listens: the dial times out.
		setEnv(t, map[string]string{"KUMA_URL": "http://127.0.0.1:1", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p"})
		exec := core.NewExecutor(true)
		c, err := New(exec)
		if err != nil || c.exec != exec || c.tracked == nil || c.dial == nil || c.coordinator == nil {
			t.Fatalf("client not wired: %+v", c)
		}
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.connecting })
		if c.client != nil {
			t.Error("client should stay nil when the dial fails")
		}
	})
}

func TestName(t *testing.T) {
	if got := (&Client{}).Name(); got != "Uptime Kuma" {
		t.Errorf("Name() = %q", got)
	}
}

// shortConnectTimeout makes dials to a dead address fail fast.
func shortConnectTimeout(t *testing.T) {
	old := connectTimeout
	connectTimeout = 200 * time.Millisecond
	t.Cleanup(func() { connectTimeout = old })
}

func TestDialKumaFailure(t *testing.T) {
	shortConnectTimeout(t)
	api, err := dialKuma(context.Background(), "http://127.0.0.1:1", "u", "p")
	if err == nil {
		t.Fatal("dialKuma() = nil error, want a connection error")
	}
	if api != nil {
		t.Errorf("dialKuma() returned a non-nil interface on error: %#v", api)
	}
}

func TestDialKumaSuccess(t *testing.T) {
	old := newKumaClient
	t.Cleanup(func() { newKumaClient = old })
	var gotURL string
	var gotOpts int
	newKumaClient = func(ctx context.Context, url, u, p string, opts ...kumaClient.Option) (*kumaClient.Client, error) {
		gotURL, gotOpts = url, len(opts)
		return fakeKumaConstructor(ctx, url, u, p, opts...)
	}
	api, err := dialKuma(context.Background(), "http://kuma:3001", "u", "p")
	if err != nil || api == nil {
		t.Fatalf("dialKuma() = %v, %v", api, err)
	}
	if gotURL != "http://kuma:3001" || gotOpts != 1 {
		t.Errorf("constructor called with url=%q and %d options, want the URL and a connect timeout", gotURL, gotOpts)
	}
}

func TestDialKumaAutosetup(t *testing.T) {
	setupRequired := errors.New("server does require setup, but autosetup is disabled")
	tests := []struct {
		name      string
		firstErr  error // what the plain login returns
		wantCalls []int // options passed on each call: 1 = connect timeout, 2 = + WithAutosetup
		wantErr   bool
	}{
		{"set up already: one plain login", nil, []int{1}, false},
		{"not set up: login, then setup", setupRequired, []int{1, 2}, false},
		{"wrong password: no setup", kumaClient.ErrInvalidCredentials, []int{1}, true},
		{"timeout: no setup", fmt.Errorf("wait for ready: %w", context.DeadlineExceeded), []int{1}, true},
		{"unreachable: no setup", &net.OpError{Op: "dial", Err: errors.New("refused")}, []int{1}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			old := newKumaClient
			t.Cleanup(func() { newKumaClient = old })
			var calls []int
			newKumaClient = func(ctx context.Context, url, u, p string, opts ...kumaClient.Option) (*kumaClient.Client, error) {
				calls = append(calls, len(opts))
				if len(calls) == 1 && tc.firstErr != nil {
					return nil, tc.firstErr
				}
				return fakeKumaConstructor(ctx, url, u, p, opts...)
			}
			api, err := dialKumaAutosetup(context.Background(), "http://kuma:3001", "u", "p")
			if (err != nil) != tc.wantErr || (err == nil) != (api != nil) {
				t.Errorf("dialKumaAutosetup() = %v, %v; want error %v", api, err, tc.wantErr)
			}
			if !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Errorf("constructor calls (options each) = %v, want %v", calls, tc.wantCalls)
			}
		})
	}

	t.Run("a fresh 2.x asking for its database goes straight to the setup", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/entry-page" {
				_, _ = w.Write([]byte(`{"type":"setup-database"}`))
			}
		}))
		t.Cleanup(srv.Close)
		old := newKumaClient
		t.Cleanup(func() { newKumaClient = old })
		var calls []int
		newKumaClient = func(ctx context.Context, url, u, p string, opts ...kumaClient.Option) (*kumaClient.Client, error) {
			calls = append(calls, len(opts))
			return fakeKumaConstructor(ctx, url, u, p, opts...)
		}
		if _, err := dialKumaAutosetup(context.Background(), srv.URL, "u", "p"); err != nil || !reflect.DeepEqual(calls, []int{2}) {
			t.Errorf("err = %v, constructor calls = %v, want a single setup [2]", err, calls)
		}
	})

	t.Run("New uses it only when KUMA_AUTOSETUP is on", func(t *testing.T) {
		old := newKumaClient
		t.Cleanup(func() { newKumaClient = old })
		for _, on := range []string{"false", "true"} {
			var opts atomic.Int32
			newKumaClient = func(ctx context.Context, url, u, p string, o ...kumaClient.Option) (*kumaClient.Client, error) {
				opts.Store(int32(len(o)))
				return nil, errors.New("server does require setup, but autosetup is disabled")
			}
			setEnv(t, map[string]string{"KUMA_URL": "http://kuma", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p", "KUMA_AUTOSETUP": on})
			c, err := New(nil)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.connecting })
			if want := map[string]int32{"false": 1, "true": 2}[on]; opts.Load() != want {
				t.Errorf("KUMA_AUTOSETUP=%s: last dial had %d options, want %d", on, opts.Load(), want)
			}
		}
	})
}

func TestEnsureConnected(t *testing.T) {
	t.Run("connects in the background, then reports connected", func(t *testing.T) {
		f := newFakeKuma()
		release := make(chan struct{})
		c := &Client{cfg: baseConfig(), tracked: map[string]int64{}}
		c.cfg.CoordinatorMode = "client"
		c.cfg.CoordinatorURL = "http://coordinator"
		c.dial = func(context.Context, string, string, string) (kumaAPI, error) { <-release; return f, nil }

		if err := c.ensureConnected(); err == nil {
			t.Fatal("first call should report a background connection")
		}
		if err := c.ensureConnected(); err == nil {
			t.Fatal("a call while connecting should report it")
		}
		close(release)
		waitFor(t, func() bool { return c.ensureConnected() == nil })
		if c.statusManager == nil || c.tagManager == nil || c.synced {
			t.Errorf("managers not built after connecting: %+v", c)
		}
	})

	t.Run("a failed dial is retried on the next call after redialDelay", func(t *testing.T) {
		old := redialDelay
		redialDelay = 0
		t.Cleanup(func() { redialDelay = old })
		f := newFakeKuma()
		var attempts atomic.Int32
		c := &Client{cfg: baseConfig(), tracked: map[string]int64{}}
		c.cfg.CoordinatorMode = "client"
		c.cfg.CoordinatorURL = "http://coordinator"
		c.dial = func(context.Context, string, string, string) (kumaAPI, error) {
			if attempts.Add(1) == 1 {
				return nil, errInjected
			}
			return f, nil
		}
		_ = c.ensureConnected()
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.connecting })
		if c.client != nil {
			t.Fatal("client set after a failed dial")
		}
		_ = c.ensureConnected()
		waitFor(t, func() bool { return c.ensureConnected() == nil })
		if attempts.Load() != 2 {
			t.Errorf("dial attempts = %d, want 2", attempts.Load())
		}
	})
}

func TestSyncState(t *testing.T) {
	t.Run("not connected yet: no error, sync deferred", func(t *testing.T) {
		c := &Client{cfg: baseConfig(), tracked: map[string]int64{}}
		c.dial = func(context.Context, string, string, string) (kumaAPI, error) { return nil, errInjected }
		if err := c.SyncState(); err != nil {
			t.Errorf("SyncState() = %v, want nil", err)
		}
	})

	t.Run("loads monitors and tags and seeds attached tags", func(t *testing.T) {
		f := newFakeKuma()
		f.tags["roma"] = tagOf(7, "roma")
		web := f.addMonitor("web (web)", "https://web.example.com", 7)
		f.addMonitor("no url", "")
		c := connectedClient(t, f, baseConfig(), false)

		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		if want := map[string]int64{"https://web.example.comweb (web)": web}; !reflect.DeepEqual(c.tracked, want) {
			t.Errorf("tracked = %v, want %v", c.tracked, want)
		}
		if !c.tagManager.attachedCache[web][7] {
			t.Error("existing tag attachment not seeded")
		}
		if c.tagManager.tagsCache["roma"] != 7 {
			t.Errorf("tag cache = %v", c.tagManager.tagsCache)
		}
		if !c.synced {
			t.Error("synced not set")
		}
	})

	t.Run("puts back on resync a monitor moved by hand", func(t *testing.T) {
		f := newFakeKuma()
		c := connectedClient(t, f, baseConfig(), false)
		app := []core.Service{enabled("app", "Host(`app.example.com`)", "mesh.kuma.pages", "home:Apps")}
		if err := c.Process(app); err != nil {
			t.Fatal(err)
		}
		drain(c)
		id := c.tracked["https://app.example.comapp (app)"]
		f.addPage("home", groupOf("Apps"), groupOf("Elsewhere", id)) // moved in the Kuma UI

		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		if err := c.Process(app); err != nil {
			t.Fatal(err)
		}
		drain(c)
		if got, want := f.layout("home"), []string{"Apps: " + itoa(id), "Elsewhere:"}; !reflect.DeepEqual(got, want) {
			t.Errorf("layout = %v, want %v", got, want)
		}
	})

	t.Run("failing to list monitors drops the connection", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["GetMonitors"] = errInjected
		c := connectedClient(t, f, baseConfig(), false)
		if err := c.SyncState(); err == nil {
			t.Fatal("SyncState() = nil, want error")
		}
		if c.client != nil || c.synced {
			t.Error("connection should be reset after GetMonitors fails")
		}
	})

	t.Run("status page and tag failures are tolerated", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["GetStatusPages"] = errInjected
		f.fail["GetTags"] = errInjected
		c := connectedClient(t, f, baseConfig(), false)
		if err := c.SyncState(); err != nil {
			t.Fatalf("SyncState() = %v, want nil", err)
		}
		if !c.synced {
			t.Error("synced not set")
		}
	})
}

func TestProcess(t *testing.T) {
	web := enabled("web", "Host(`web.example.com`)")

	t.Run("not connected: nothing happens", func(t *testing.T) {
		c := &Client{cfg: baseConfig(), tracked: map[string]int64{}}
		c.dial = func(context.Context, string, string, string) (kumaAPI, error) { return nil, errInjected }
		if err := c.Process([]core.Service{web}); err != nil {
			t.Errorf("Process() = %v", err)
		}
	})

	t.Run("lazily syncs before the first run", func(t *testing.T) {
		f := newFakeKuma()
		existing := f.addMonitor("web (web)", "https://web.example.com")
		c := connectedClient(t, f, baseConfig(), false)
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if f.countCalls("CreateMonitor") != 0 {
			t.Error("an existing monitor must be reused, not re-created")
		}
		if c.tracked["https://web.example.comweb (web)"] != existing {
			t.Errorf("tracked = %v", c.tracked)
		}
	})

	t.Run("a failed lazy sync is reported", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["GetMonitors"] = errInjected
		c := connectedClient(t, f, baseConfig(), false)
		if err := c.Process([]core.Service{web}); err == nil {
			t.Error("Process() = nil, want error")
		}
	})

	tests := []struct {
		name       string
		autoEnable bool
		services   []core.Service
		want       []string
	}{
		{"auto-enable off: only opted-in services", false, []core.Service{
			web, svc("other", map[string]string{"traefik.http.routers.o.rule": "Host(`o.example.com`)"}),
		}, []string{"web (web) -> https://web.example.com"}},
		{"auto-enable on: opt-out via mesh.managed", true, []core.Service{
			svc("a", map[string]string{"traefik.http.routers.a.rule": "Host(`a.example.com`)"}),
			svc("b", map[string]string{"traefik.http.routers.b.rule": "Host(`b.example.com`)", "mesh.managed": "false"}),
		}, []string{"a (a) -> https://a.example.com"}},
		{"routers without a URL are skipped", true, []core.Service{{Name: "worker"}}, nil},
		{"router-less service with hosts gets a default monitor", true, []core.Service{{Name: "svc", Hosts: []string{"svc.example.com"}}}, []string{
			"svc (default) -> https://svc.example.com",
		}},
		{"two routers with the same URL and name share one monitor", true, []core.Service{
			svc("dup", map[string]string{
				"traefik.http.routers.a.rule": "Host(`same.example.com`)",
				"traefik.http.routers.b.rule": "Host(`same.example.com`)",
				"mesh.kuma.name":              "Same",
			}),
		}, []string{"Same -> https://same.example.com"}},
		{"same URL with different names gets two monitors", true, []core.Service{
			svc("one", map[string]string{"traefik.http.routers.a.rule": "Host(`same.example.com`)"}),
			svc("two", map[string]string{"traefik.http.routers.b.rule": "Host(`same.example.com`)"}),
		}, []string{"one (a) -> https://same.example.com", "two (b) -> https://same.example.com"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeKuma()
			cfg := baseConfig()
			cfg.AutoEnable = tc.autoEnable
			c := connectedClient(t, f, cfg, false)
			if err := c.Process(tc.services); err != nil {
				t.Fatal(err)
			}
			if got := f.monitorNames(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("monitors = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("later runs reuse monitors, even with allow_duplicates", func(t *testing.T) {
		f := newFakeKuma()
		c := connectedClient(t, f, baseConfig(), false)
		dupOK := enabled("api", "Host(`api.example.com`)", "mesh.kuma.allow_duplicates", "true")
		for range 3 {
			if err := c.Process([]core.Service{web, dupOK}); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(f.monitorNames()); n != 2 {
			t.Errorf("%d monitors after 3 runs, want 2: %v", n, f.monitorNames())
		}
	})

	t.Run("a failed create is reported and retried", func(t *testing.T) {
		f := newFakeKuma()
		c := connectedClient(t, f, baseConfig(), false)
		f.fail["CreateMonitor"] = errInjected
		if err := c.Process([]core.Service{web}); err == nil {
			t.Fatal("Process() = nil, want error")
		}
		delete(f.fail, "CreateMonitor")
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if len(f.monitorNames()) != 1 {
			t.Errorf("monitors = %v", f.monitorNames())
		}
	})

	t.Run("dry run creates, tags and attaches nothing", func(t *testing.T) {
		f := newFakeKuma()
		cfg := baseConfig()
		cfg.DefaultTags = []string{"roma"}
		cfg.GlobalStatusPageSlug = "home"
		c := connectedClient(t, f, cfg, true)
		_ = c.SyncState()
		f.takeCalls()
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		drain(c)
		if calls := f.takeCalls(); len(calls) != 0 {
			t.Errorf("calls = %v, want none", calls)
		}
	})

	t.Run("new monitors are tagged and placed on status pages", func(t *testing.T) {
		f := newFakeKuma()
		cfg := baseConfig()
		cfg.DefaultTags = []string{"roma"}
		cfg.GlobalStatusPageSlug = "home"
		c := connectedClient(t, f, cfg, false)
		app := enabled("app", "Host(`app.example.com`)", "mesh.kuma.tags", "prod:#ff0000", "mesh.kuma.group", "Apps")
		if err := c.Process([]core.Service{app}); err != nil {
			t.Fatal(err)
		}
		drain(c)
		id := c.tracked["https://app.example.comapp (app)"]
		if got := len(f.monitorTags[id]); got != 2 {
			t.Errorf("monitor has %d tags, want 2 (roma, prod)", got)
		}
		if got, want := f.layout("home"), []string{"Apps: " + itoa(id)}; !reflect.DeepEqual(got, want) {
			t.Errorf("layout = %v, want %v", got, want)
		}
	})

	t.Run("a failed tag is reported, the monitor is still placed", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["CreateTag"] = errInjected
		cfg := baseConfig()
		cfg.DefaultTags = []string{"roma"}
		cfg.GlobalStatusPageSlug = "home"
		c := connectedClient(t, f, cfg, false)
		if err := c.Process([]core.Service{web}); !errors.Is(err, errInjected) {
			t.Errorf("Process() = %v, want %v", err, errInjected)
		}
		drain(c)
		if got := f.layout("home"); len(got) != 1 {
			t.Errorf("layout = %v, want the monitor placed", got)
		}
	})

	t.Run("status_page_binding maps the router host to the page", func(t *testing.T) {
		f := newFakeKuma()
		c := connectedClient(t, f, baseConfig(), false)
		bound := svc("status", map[string]string{
			"traefik.http.routers.s.rule":     "Host(`status.example.com`)",
			"mesh.kuma.status_page_binding":   "public",
			"mesh.routers.none.kuma.anything": "x",
		})
		hostless := core.Service{Name: "nohost", Labels: map[string]string{"mesh.kuma.status_page_binding": "public"}}
		if err := c.Process([]core.Service{bound, hostless}); err != nil {
			t.Fatal(err)
		}
		if got, want := f.domains("public"), []string{"status.example.com"}; !reflect.DeepEqual(got, want) {
			t.Errorf("domains = %v, want %v", got, want)
		}
	})

	t.Run("a failed binding is reported but does not stop monitoring", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["AddStatusPage"] = errInjected
		c := connectedClient(t, f, baseConfig(), false)
		bound := enabled("s", "Host(`s.example.com`)", "mesh.kuma.status_page_binding", "public")
		if err := c.Process([]core.Service{bound}); !errors.Is(err, errInjected) {
			t.Errorf("Process() = %v, want %v", err, errInjected)
		}
		if len(f.monitorNames()) != 1 {
			t.Errorf("monitors = %v", f.monitorNames())
		}
	})
}

func TestResetClient(t *testing.T) {
	f := newFakeKuma()
	c := connectedClient(t, f, baseConfig(), false)
	c.synced = true
	coordinator := c.coordinator
	c.resetClient()
	if c.client != nil || c.statusManager != nil || c.tagManager != nil || c.synced {
		t.Errorf("resetClient left state behind: %+v", c)
	}
	if c.coordinator != coordinator {
		t.Error("resetClient must keep the coordinator: it outlives connections")
	}
	if f.countCalls("Disconnect") != 1 {
		t.Error("resetClient must disconnect the old client")
	}
}

// fakeKumaConstructor stands in for kumaClient.New without a server.
func fakeKumaConstructor(context.Context, string, string, string, ...kumaClient.Option) (*kumaClient.Client, error) {
	return &kumaClient.Client{}, nil
}

// timeoutOnCreate is a fake whose CreateMonitor behaves like the library when the server
// applied the create but the update event never arrived: a valid ID plus ErrUpdateEventTimeout.
type timeoutOnCreate struct{ *fakeKuma }

func (f timeoutOnCreate) CreateMonitor(ctx context.Context, mon monitor.Monitor) (int64, error) {
	id, err := f.fakeKuma.CreateMonitor(ctx, mon)
	if err != nil {
		return 0, err
	}
	return id, fmt.Errorf("create monitor: %w", &kumaClient.UpdateEventTimeoutError{Command: "add", ID: id, Err: context.DeadlineExceeded})
}

// A create whose update event timed out still created the monitor: the next cycle must not
// create it again.
func TestCreateMonitorUpdateEventTimeoutAdoptsID(t *testing.T) {
	f := newFakeKuma()
	c := connectedClient(t, f, baseConfig(), false)
	c.client = timeoutOnCreate{f}
	c.synced = true

	services := []core.Service{enabled("a", "Host(`a.example.com`)")}
	for range 2 {
		if err := c.Process(services); err != nil {
			t.Fatalf("Process() = %v, want the timeout treated as success", err)
		}
	}

	if got := f.monitorNames(); len(got) != 1 {
		t.Errorf("monitors after two cycles = %v, want exactly one (ID from ErrUpdateEventTimeout must be adopted)", got)
	}
}

// The library never reconnects a dropped connection: TMC must dial a new one and resume on it.
func TestReconnectsAfterConnectionLost(t *testing.T) {
	old, fresh := newFakeKuma(), newFakeKuma()
	c := connectedClient(t, old, baseConfig(), false)
	var dials atomic.Int32
	c.dial = func(context.Context, string, string, string) (kumaAPI, error) {
		dials.Add(1)
		return fresh, nil
	}

	if err := c.Process([]core.Service{enabled("a", "Host(`a.example.com`)")}); err != nil {
		t.Fatalf("first cycle: %v", err)
	}

	deadConnection(old)
	services := []core.Service{enabled("a", "Host(`a.example.com`)"), enabled("b", "Host(`b.example.com`)")}
	var lastErr error
	for range 5 {
		lastErr = c.Process(services)
		time.Sleep(20 * time.Millisecond) // let a background dial finish
	}

	if dials.Load() == 0 {
		t.Errorf("never dialed again after ErrConnectionLost; last cycle error: %v", lastErr)
	}
	if got := fresh.monitorNames(); len(got) == 0 {
		t.Errorf("no monitor created on the new connection after 5 cycles, still on the dead one (client is old: %v)", c.client == old)
	}
}

// The coordinator outlives reconnects: attach requests arriving over HTTP after a reconnect are
// applied on the new connection, not the dead one.
func TestServerCoordinatorFollowsReconnect(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", l.Addr())
	}
	port := fmt.Sprint(addr.Port)
	_ = l.Close()

	cfg := baseConfig()
	cfg.CoordinatorPort, cfg.CoordinatorToken = port, "s3cret"
	first, second := newFakeKuma(), newFakeKuma()
	conns := []kumaAPI{first, second}
	var n atomic.Int32
	c := &Client{cfg: cfg, exec: core.NewExecutor(false), tracked: map[string]int64{}}
	c.dial = func(context.Context, string, string, string) (kumaAPI, error) {
		return conns[n.Add(1)-1], nil
	}
	c.coordinator = NewCoordinator(cfg, false, c.statusPages, c.connectionLost)
	connected := func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.client != nil }

	_ = c.ensureConnected()
	waitFor(t, connected)
	url := "http://127.0.0.1:" + port + "/api/kuma/attach"
	post := func(body string) error {
		req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer s3cret")
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	waitFor(t, func() bool { return post("{}") == nil })

	c.resetClient() // what doSync does when the connection fails
	_ = c.ensureConnected()
	waitFor(t, connected)
	if c.client != second {
		t.Fatal("setup: reconnect did not use the second connection")
	}

	if err := post(`{"monitor_id":7,"monitor_name":"m","labels":{"mesh.kuma.pages":"home:Apps"}}`); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && second.layout("home") == nil && first.layout("home") == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if want := []string{"Apps: 7"}; !reflect.DeepEqual(second.layout("home"), want) {
		t.Errorf("attach over HTTP after reconnect: new connection layout = %v, old connection layout = %v; want it on the new one", second.layout("home"), first.layout("home"))
	}
}

// A connection drop seen by the coordinator (which runs outside Process) resets the client on
// the next cycle.
func TestCoordinatorConnectionLostReconnects(t *testing.T) {
	f := newFakeKuma()
	c := connectedClient(t, f, baseConfig(), false)
	c.synced = true
	deadConnection(f)
	c.coordinator.RequestAttach(attachFor(7))
	drain(c)

	if err := c.Process(nil); err != nil {
		t.Fatal(err)
	}
	if f.countCalls("Disconnect") != 1 {
		t.Error("the dead connection was not dropped")
	}
}

// The queue holds 100 and every cycle re-sends every monitor: monitors already placed must not
// crowd out the rest, or the same tail is dropped every cycle.
func TestMoreThan100MonitorsAllAttached(t *testing.T) {
	f := newFakeKuma()
	c := connectedClient(t, f, baseConfig(), false)
	c.synced = true

	const total = 150
	var services []core.Service
	for i := range total {
		name := fmt.Sprintf("s%03d", i)
		services = append(services, enabled(name, "Host(`"+name+".example.com`)", "mesh.kuma.pages", "home:Apps"))
	}
	for range 3 {
		if err := c.Process(services); err != nil {
			t.Fatal(err)
		}
		drain(c) // best case: the queue is empty before the next cycle
	}

	layout := f.layout("home")
	if len(layout) != 1 {
		t.Fatalf("layout = %v", layout)
	}
	if got := len(strings.Fields(strings.TrimPrefix(layout[0], "Apps:"))); got != total {
		t.Errorf("monitors attached after 3 cycles = %d, want %d", got, total)
	}
}
