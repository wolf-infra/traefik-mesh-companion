package gatus

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

func svc(name string, labels map[string]string) core.Service {
	return traefik.ServiceFromLabels(name, labels)
}

var (
	web = svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)"})
	api = svc("api", map[string]string{
		"traefik.http.routers.api.rule": "Host(`api.example.com`)",
		"mesh.gatus.enable":             "true",
	})
)

func TestNew(t *testing.T) {
	t.Run("missing config is an error", func(t *testing.T) {
		t.Setenv("GATUS_BRIDGE_URL", "")
		if c, err := New(nil, false); c != nil || err == nil {
			t.Errorf("New() = %+v, %v; want an error", c, err)
		}
	})
	t.Run("valid config builds a client", func(t *testing.T) {
		t.Setenv("GATUS_BRIDGE_URL", "http://bridge:8080")
		t.Setenv("GATUS_AUTO_ENABLE", "")
		t.Setenv("GATUS_CLEANUP", "")
		exec := core.NewExecutor(true)
		c, err := New(exec, true)
		if err != nil || c.exec != exec || !c.guard.Force || !c.cfg.Cleanup || c.http == nil || c.tracked == nil || c.cfg.BridgeURL != "http://bridge:8080" {
			t.Errorf("client not wired: %+v", c)
		}
	})
}

func TestName(t *testing.T) {
	if got := (&Client{}).Name(); got != "Gatus Bridge" {
		t.Errorf("Name() = %q", got)
	}
}

func TestSyncState(t *testing.T) {
	t.Run("without config it does nothing", func(t *testing.T) {
		if err := (&Client{}).SyncState(); err != nil {
			t.Errorf("SyncState() = %v", err)
		}
	})

	t.Run("loads owned endpoints, including names with slashes", func(t *testing.T) {
		a := mine(GatusEndpoint{Name: "web-web", Group: "Infrastructure", URL: "https://web.example.com"})
		b := mine(GatusEndpoint{Name: "ns/app-ns-app", Group: "k8s/prod", URL: "https://app.example.com"})
		manual := GatusEndpoint{Name: "router", Group: "Network", URL: "https://192.168.1.1"}
		f, srv := newFakeBridge(t, a, b, manual)
		c := newTestClient(srv, false, false)
		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		want := map[endpointKey]GatusEndpoint{keyOf(a): a, keyOf(b): b}
		if !reflect.DeepEqual(c.tracked, want) {
			t.Errorf("tracked = %+v, want %+v", c.tracked, want)
		}
		if f.authSeen[0] != "Bearer "+testKey {
			t.Errorf("Authorization = %q", f.authSeen[0])
		}
	})

	t.Run("no API key sends no Authorization header", func(t *testing.T) {
		f, srv := newFakeBridge(t)
		c := newTestClient(srv, false, false)
		c.cfg.APIKey = ""
		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		if f.authSeen[0] != "" {
			t.Errorf("Authorization = %q, want none", f.authSeen[0])
		}
	})

	failures := []struct {
		name  string
		setup func(f *fakeBridge, c *Client, srv *httptest.Server)
	}{
		{"server error", func(f *fakeBridge, _ *Client, _ *httptest.Server) { f.fail["GET"] = 500 }},
		{"unauthorized", func(f *fakeBridge, _ *Client, _ *httptest.Server) { f.fail["GET"] = 401 }},
		{"malformed JSON", func(f *fakeBridge, _ *Client, _ *httptest.Server) { f.badJSON = true }},
		{"unreachable", func(_ *fakeBridge, _ *Client, srv *httptest.Server) { srv.Close() }},
		{"invalid URL", func(_ *fakeBridge, c *Client, _ *httptest.Server) { c.cfg.BridgeURL = "http://bad\x7f" }},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeBridge(t, GatusEndpoint{Name: "x", Group: "g"})
			c := newTestClient(srv, false, false)
			tc.setup(f, c, srv)
			if err := c.SyncState(); err == nil {
				t.Error("SyncState() = nil, want error")
			}
			if len(c.tracked) != 0 {
				t.Errorf("tracked = %v, want empty", c.tracked)
			}
		})
	}
}

func TestProcessEnablement(t *testing.T) {
	tests := []struct {
		name       string
		autoEnable bool
		services   []core.Service
		want       []string
	}{
		{"auto-enable off: only opted-in services", false, []core.Service{web, api}, []string{"Infrastructure/api-api -> https://api.example.com"}},
		{"auto-enable on: every service", true, []core.Service{web, api}, []string{
			"Infrastructure/api-api -> https://api.example.com",
			"Infrastructure/web-web -> https://web.example.com",
		}},
		{"auto-enable on: opt-out is honoured", true, []core.Service{svc("off", map[string]string{
			"traefik.http.routers.off.rule": "Host(`off.example.com`)",
			"mesh.gatus.enable":             "FALSE",
		})}, nil},
		{"router-level opt-out beats the service label", false, []core.Service{svc("multi", map[string]string{
			"traefik.http.routers.a.rule": "Host(`a.example.com`)",
			"traefik.http.routers.b.rule": "Host(`b.example.com`)",
			"mesh.gatus.enable":           "true",
			"mesh.routers.b.gatus.enable": "false",
		})}, []string{"Infrastructure/multi-a -> https://a.example.com"}},
		{"services without a URL are skipped", true, []core.Service{{Name: "worker"}}, nil},
		{"router-less service with hosts is monitored", true, []core.Service{{Name: "svc", Hosts: []string{"svc.example.com"}}}, []string{
			"Infrastructure/svc-default -> https://svc.example.com",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeBridge(t)
			c := newTestClient(srv, tc.autoEnable, false)
			if err := c.Process(tc.services); err != nil {
				t.Fatal(err)
			}
			if got := f.state(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("endpoints = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestProcessLifecycle(t *testing.T) {
	f, srv := newFakeBridge(t)
	c := newTestClient(srv, true, false)
	c.guard.Force = true // removing the last endpoint would trip the brake, tested apart
	webMoved := svc("web", map[string]string{
		"traefik.http.routers.web.rule": "Host(`web.example.com`)",
		"mesh.gatus.url":                "/healthz",
	})

	steps := []struct {
		name      string
		services  []core.Service
		wantCalls []string
		wantState []string
	}{
		{"first run syncs, then creates", []core.Service{web}, []string{"GET", "POST Infrastructure/web-web"}, []string{"Infrastructure/web-web -> https://web.example.com"}},
		{"unchanged input makes no calls", []core.Service{web}, nil, []string{"Infrastructure/web-web -> https://web.example.com"}},
		{"a changed label replaces the endpoint", []core.Service{webMoved}, []string{"DELETE Infrastructure/web-web", "POST Infrastructure/web-web"}, []string{"Infrastructure/web-web -> https://web.example.com/healthz"}},
		{"unchanged again makes no calls", []core.Service{webMoved}, nil, []string{"Infrastructure/web-web -> https://web.example.com/healthz"}},
		{"a removed service is kept for one sync", nil, nil, []string{"Infrastructure/web-web -> https://web.example.com/healthz"}},
		{"then deleted", nil, []string{"DELETE Infrastructure/web-web"}, nil},
		{"nothing left, nothing to do", nil, nil, nil},
	}
	for _, s := range steps {
		if err := c.Process(s.services); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if got := f.takeCalls(); !reflect.DeepEqual(got, s.wantCalls) {
			t.Errorf("%s: calls = %v, want %v", s.name, got, s.wantCalls)
		}
		if got := f.state(); !reflect.DeepEqual(got, s.wantState) {
			t.Errorf("%s: endpoints = %v, want %v", s.name, got, s.wantState)
		}
	}
}

func TestProcessAfterSyncState(t *testing.T) {
	t.Run("an endpoint the bridge already has is left alone", func(t *testing.T) {
		// Body, Client and UI are not stored by the bridge, so they must not count as a change.
		insecure := svc("web", map[string]string{
			"traefik.http.routers.web.rule": "Host(`web.example.com`)",
			"mesh.gatus.insecure":           "true",
			"mesh.gatus.body":               "ping",
			"mesh.gatus.ui.description":     "Web",
		})
		stored := mine((&Client{}).buildPayload(insecure, insecure.Routers[0]))
		stored.Body, stored.Client, stored.UI = "", nil, nil
		f, srv := newFakeBridge(t, stored)
		c := newTestClient(srv, true, false)
		if err := c.SyncState(); err != nil {
			t.Fatal(err)
		}
		f.takeCalls()
		if err := c.Process([]core.Service{insecure}); err != nil {
			t.Fatal(err)
		}
		if got := f.takeCalls(); len(got) != 0 {
			t.Errorf("calls = %v, want none", got)
		}
	})

	t.Run("only owned endpoints that are no longer discovered are removed", func(t *testing.T) {
		// manual has no owner header and matches nothing TMC wants, so it is never adopted.
		orphan := mine(GatusEndpoint{Name: "ns/old-ns-old", Group: "k8s/prod", URL: "https://old.example.com"})
		manual := GatusEndpoint{Name: "router", Group: "Network", URL: "https://192.168.1.1"}
		other := GatusEndpoint{Name: "nas-nas", Group: "Infrastructure", URL: "https://nas.example.com",
			Headers: map[string]string{ownerHeader: "tmc-other-host"}}
		f, srv := newFakeBridge(t, orphan, manual, other)
		c := newTestClient(srv, true, false)
		c.guard.Force = true
		_ = c.SyncState()
		f.takeCalls()
		for range 2 { // the grace period keeps it for one sync
			if err := c.Process(nil); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.takeCalls(), []string{"DELETE k8s/prod/ns/old-ns-old"}; !reflect.DeepEqual(got, want) {
			t.Errorf("calls = %v, want %v", got, want)
		}
		want := []string{"Infrastructure/nas-nas -> https://nas.example.com", "Network/router -> https://192.168.1.1"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("endpoints = %v, want %v", got, want)
		}
	})

	t.Run("a headerless endpoint TMC wants is adopted with the owner header", func(t *testing.T) {
		old := GatusEndpoint{Name: "web-web", Group: "Infrastructure", URL: "https://web.example.com",
			Method: "GET", Interval: "60s", Conditions: []string{"[STATUS] == 200", "[RESPONSE_TIME] < 500"}}
		f, srv := newFakeBridge(t, old)
		c := newTestClient(srv, true, false)
		_ = c.SyncState()
		f.takeCalls()
		for range 2 {
			if err := c.Process([]core.Service{web}); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.takeCalls(), []string{"DELETE Infrastructure/web-web", "POST Infrastructure/web-web"}; !reflect.DeepEqual(got, want) {
			t.Errorf("calls = %v, want %v", got, want)
		}
		if got := f.endpoints[keyOf(old)].Headers[ownerHeader]; got != testOwner {
			t.Errorf("owner header = %q, want %q", got, testOwner)
		}
	})

	t.Run("a name taken by another instance is reported, not adopted", func(t *testing.T) {
		other := GatusEndpoint{Name: "web-web", Group: "Infrastructure", URL: "https://other.example.com",
			Headers: map[string]string{ownerHeader: "tmc-other-host"}}
		f, srv := newFakeBridge(t, other)
		c := newTestClient(srv, true, false)
		_ = c.SyncState()
		for range 2 { // never tracked, so never deleted by a later run either
			if err := c.Process([]core.Service{web}); err == nil {
				t.Error("Process() = nil, want an error for the unapplied endpoint")
			}
		}
		if got, want := f.state(), []string{"Infrastructure/web-web -> https://other.example.com"}; !reflect.DeepEqual(got, want) {
			t.Errorf("endpoints = %v, want %v", got, want)
		}
		if len(c.tracked) != 0 {
			t.Errorf("tracked = %v, want empty", c.tracked)
		}
	})
}

func TestTwoInstancesShareABridge(t *testing.T) {
	f, srv := newFakeBridge(t)
	a := newTestClient(srv, true, false)
	b := newTestClient(srv, true, false)
	b.cfg.Owner = "tmc-other-host"

	if err := a.Process([]core.Service{web}); err != nil {
		t.Fatal(err)
	}
	for cycle := 1; cycle <= 3; cycle++ { // b first syncs after a created web-web
		if err := a.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if err := b.Process([]core.Service{api}); err != nil {
			t.Fatal(err)
		}
		want := []string{"Infrastructure/api-api -> https://api.example.com", "Infrastructure/web-web -> https://web.example.com"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("cycle %d: endpoints = %v, want %v", cycle, got, want)
		}
	}
}

func TestProcessAfterFailedSyncState(t *testing.T) {
	// The bridge never overwrites on POST, so without its state a changed endpoint would stay
	// stale and a removed one would linger: Process must sync before writing anything.
	stale := mine(GatusEndpoint{Name: "web-web", Group: "Infrastructure", URL: "https://old.example.com",
		Method: "GET", Interval: "60s", Conditions: []string{"[STATUS] == 200", "[RESPONSE_TIME] < 500"}})
	gone := mine(GatusEndpoint{Name: "removed-removed", Group: "Infrastructure", URL: "https://removed.example.com"})
	f, srv := newFakeBridge(t, stale, gone)
	c := newTestClient(srv, true, false)

	f.fail[http.MethodGet] = http.StatusServiceUnavailable
	if err := c.SyncState(); err == nil {
		t.Fatal("SyncState() = nil while the bridge is down")
	}
	if err := c.Process([]core.Service{web}); err == nil {
		t.Fatal("Process() = nil while the bridge is still down")
	}
	if got := f.takeCalls(); !reflect.DeepEqual(got, []string{"GET (failed)", "GET (failed)"}) {
		t.Errorf("calls = %v, want only the failed syncs", got)
	}

	delete(f.fail, http.MethodGet) // the bridge comes back
	for cycle := 1; cycle <= 3; cycle++ {
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if cycle == 1 {
			continue // the removed endpoint is kept for one sync (grace period)
		}
		want := []string{"Infrastructure/web-web -> https://web.example.com"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("cycle %d: endpoints = %v, want %v", cycle, got, want)
		}
	}
}

func TestProcessDuplicates(t *testing.T) {
	f, srv := newFakeBridge(t)
	c := newTestClient(srv, true, false)
	// Both routers resolve to the same name: only the first is created, and nothing is deleted.
	dup := svc("dup", map[string]string{
		"traefik.http.routers.a.rule": "Host(`a.example.com`)",
		"traefik.http.routers.b.rule": "Host(`b.example.com`)",
		"mesh.gatus.name":             "Shared",
	})
	for range 2 {
		if err := c.Process([]core.Service{dup}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := f.state(), []string{"Infrastructure/Shared -> https://a.example.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf("endpoints = %v, want %v", got, want)
	}
	if got, want := f.takeCalls(), []string{"GET", "POST Infrastructure/Shared"}; !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

func TestProcessFailures(t *testing.T) {
	t.Run("without config it does nothing", func(t *testing.T) {
		if err := (&Client{}).Process([]core.Service{web}); err != nil {
			t.Errorf("Process() = %v", err)
		}
	})

	t.Run("a failed create is retried on the next run", func(t *testing.T) {
		f, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		f.fail["POST"] = 500
		if err := c.Process([]core.Service{web}); err == nil {
			t.Fatal("Process() = nil, want error")
		}
		delete(f.fail, "POST")
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if len(f.state()) != 1 {
			t.Errorf("endpoints = %v, want web", f.state())
		}
	})

	t.Run("a failed delete is retried on the next run", func(t *testing.T) {
		f, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		c.guard.Force = true
		_ = c.Process([]core.Service{web})
		_ = c.Process(nil) // starts the grace period
		f.fail["DELETE"] = 500
		if err := c.Process(nil); err == nil {
			t.Fatal("Process() = nil, want error")
		}
		delete(f.fail, "DELETE")
		if err := c.Process(nil); err != nil {
			t.Fatal(err)
		}
		if len(f.state()) != 0 {
			t.Errorf("endpoints = %v, want none", f.state())
		}
	})

	t.Run("a changed endpoint whose delete fails is not re-added", func(t *testing.T) {
		f, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		_ = c.Process([]core.Service{web})
		f.takeCalls()
		f.fail["DELETE"] = 500
		moved := svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)", "mesh.gatus.url": "/x"})
		if err := c.Process([]core.Service{moved}); err == nil {
			t.Fatal("Process() = nil, want error")
		}
		if got, want := f.takeCalls(), []string{"DELETE (failed)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("calls = %v, want %v", got, want)
		}
	})

	t.Run("deleting an endpoint the bridge already forgot is fine", func(t *testing.T) {
		f, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		c.tracked[endpointKey{"g", "ghost"}] = GatusEndpoint{Name: "ghost", Group: "g"}
		c.synced = true
		c.guard.Force = true
		for range 2 { // deleted on its second sync
			if err := c.Process(nil); err != nil {
				t.Fatalf("Process() = %v, want nil on 404", err)
			}
		}
		if len(c.tracked) != 0 {
			t.Errorf("tracked = %v, want empty", c.tracked)
		}
		_ = f
	})

	t.Run("unreachable bridge", func(t *testing.T) {
		_, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		srv.Close()
		if err := c.Process([]core.Service{web}); err == nil {
			t.Error("Process() = nil, want error")
		}
	})

	t.Run("dry run writes nothing", func(t *testing.T) {
		f, srv := newFakeBridge(t, GatusEndpoint{Name: "old", Group: "g"})
		c := newTestClient(srv, true, true)
		_ = c.SyncState()
		f.takeCalls()
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		if got := f.takeCalls(); len(got) != 0 {
			t.Errorf("calls = %v, want none", got)
		}
	})
}

func TestBuildPayload(t *testing.T) {
	c := &Client{}
	defaults := []string{"[STATUS] == 200", "[RESPONSE_TIME] < 500"}

	tests := []struct {
		name   string
		labels map[string]string
		router core.Router
		hosts  []string
		want   GatusEndpoint
	}{
		{
			name:   "defaults",
			router: core.Router{Name: "web", Hosts: []string{"app.local"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "router-less service uses the default router name and service host",
			router: core.Router{Name: "default"},
			hosts:  []string{"svc.local"},
			want:   GatusEndpoint{Name: "svc-default", Group: "Infrastructure", URL: "https://svc.local", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name: "every override",
			labels: map[string]string{
				"mesh.gatus.name":           "Primary DB",
				"mesh.gatus.group":          "Backend",
				"mesh.gatus.url":            "/healthz",
				"mesh.gatus.method":         "post",
				"mesh.gatus.interval":       "30s",
				"mesh.gatus.body":           `{"query": "SELECT 1"}`,
				"mesh.gatus.conditions":     "[STATUS] == 200, [RESPONSE_TIME] < 100",
				"mesh.gatus.insecure":       "TRUE",
				"mesh.gatus.ui.description": "Database check",
				"mesh.gatus.headers":        "Authorization: Basic dXNlcjpwYXNz, Content-Type: application/json",
			},
			router: core.Router{Name: "api", Hosts: []string{"db.local"}},
			want: GatusEndpoint{
				Name: "Primary DB", Group: "Backend", URL: "https://db.local/healthz", Method: "POST", Interval: "30s",
				Body:       `{"query": "SELECT 1"}`,
				Conditions: []string{"[STATUS] == 200", "[RESPONSE_TIME] < 100"},
				Headers:    map[string]string{"Authorization": "Basic dXNlcjpwYXNz", "Content-Type": "application/json"},
				Client:     &GatusClient{Insecure: true},
				UI:         &GatusUI{Description: "Database check"},
			},
		},
		{
			name: "router-level labels beat service labels",
			labels: map[string]string{
				"mesh.gatus.group":                        "Service",
				"mesh.routers.api.gatus.group":            "Router",
				"traefik.http.routers.api.mesh.gatus.url": "/legacy",
			},
			router: core.Router{Name: "api", Hosts: []string{"a.local"}},
			want:   GatusEndpoint{Name: "svc-api", Group: "Router", URL: "https://a.local/legacy", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "absolute URL replaces the detected one",
			labels: map[string]string{"mesh.gatus.url": "http://internal:8080/status"},
			router: core.Router{Name: "web", Hosts: []string{"app.local"}, Paths: []string{"/app"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "http://internal:8080/status", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "path is part of the detected URL",
			router: core.Router{Name: "web", Hosts: []string{"app.local"}, Paths: []string{"/app"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local/app", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "relative URL without any host yields no URL",
			labels: map[string]string{"mesh.gatus.url": "/healthz"},
			router: core.Router{Name: "default"},
			want:   GatusEndpoint{Name: "svc-default", Group: "Infrastructure", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "empty conditions are dropped",
			labels: map[string]string{"mesh.gatus.conditions": " [STATUS] == 200 ,, ,[BODY] == ok"},
			router: core.Router{Name: "web", Hosts: []string{"app.local"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local", Method: "GET", Interval: "60s", Conditions: []string{"[STATUS] == 200", "[BODY] == ok"}},
		},
		{
			name:   "only empty conditions keep the defaults",
			labels: map[string]string{"mesh.gatus.conditions": " , ,"},
			router: core.Router{Name: "web", Hosts: []string{"app.local"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "malformed headers are skipped",
			labels: map[string]string{"mesh.gatus.headers": "NoColon, : empty-name, X-Ok: 1, X-Empty:"},
			router: core.Router{Name: "web", Hosts: []string{"app.local"}},
			want: GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local", Method: "GET", Interval: "60s", Conditions: defaults,
				Headers: map[string]string{"X-Ok": "1", "X-Empty": ""}},
		},
		{
			name:   "only malformed headers leave Headers nil",
			labels: map[string]string{"mesh.gatus.headers": "NoColon"},
			router: core.Router{Name: "web", Hosts: []string{"app.local"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local", Method: "GET", Interval: "60s", Conditions: defaults},
		},
		{
			name:   "insecure other than true is ignored",
			labels: map[string]string{"mesh.gatus.insecure": "yes"},
			router: core.Router{Name: "web", Hosts: []string{"app.local"}},
			want:   GatusEndpoint{Name: "svc-web", Group: "Infrastructure", URL: "https://app.local", Method: "GET", Interval: "60s", Conditions: defaults},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := core.Service{Name: "svc", Hosts: tc.hosts, Labels: tc.labels}
			if got := c.buildPayload(s, tc.router); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("buildPayload() =\n %+v\nwant\n %+v", got, tc.want)
			}
		})
	}
}

func TestSameEndpoint(t *testing.T) {
	base := GatusEndpoint{Name: "n", Group: "g", URL: "u", Method: "GET", Interval: "60s", Conditions: []string{"a"}, Headers: map[string]string{"k": "v"}}
	mutate := func(f func(*GatusEndpoint)) GatusEndpoint {
		e := base
		e.Conditions = append([]string(nil), base.Conditions...)
		e.Headers = map[string]string{"k": "v"}
		f(&e)
		return e
	}
	tests := []struct {
		name string
		b    GatusEndpoint
		want bool
	}{
		{"identical", mutate(func(*GatusEndpoint) {}), true},
		{"body, client and UI are ignored", mutate(func(e *GatusEndpoint) {
			e.Body, e.Client, e.UI = "x", &GatusClient{Insecure: true}, &GatusUI{Description: "d"}
		}), true},
		{"missing headers differ", mutate(func(e *GatusEndpoint) { e.Headers = nil }), false},
		{"url differs", mutate(func(e *GatusEndpoint) { e.URL = "v" }), false},
		{"method differs", mutate(func(e *GatusEndpoint) { e.Method = "POST" }), false},
		{"interval differs", mutate(func(e *GatusEndpoint) { e.Interval = "30s" }), false},
		{"conditions differ", mutate(func(e *GatusEndpoint) { e.Conditions = []string{"b"} }), false},
		{"header value differs", mutate(func(e *GatusEndpoint) { e.Headers["k"] = "w" }), false},
		{"name differs", mutate(func(e *GatusEndpoint) { e.Name = "m" }), false},
		{"group differs", mutate(func(e *GatusEndpoint) { e.Group = "h" }), false},
	}
	for _, tc := range tests {
		if got := sameEndpoint(base, tc.b); got != tc.want {
			t.Errorf("%s: sameEndpoint() = %v, want %v", tc.name, got, tc.want)
		}
	}
	if !sameEndpoint(GatusEndpoint{}, GatusEndpoint{Headers: map[string]string{}}) {
		t.Error("nil and empty header maps should compare equal")
	}
}

func TestProcessEmptyDiscoveryKeepsEndpoints(t *testing.T) {
	f, srv := newFakeBridge(t)
	c := newTestClient(srv, true, false)
	if err := c.Process([]core.Service{web, api}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = c.Process(nil)
	}
	if got := f.state(); len(got) != 2 {
		t.Errorf("after empty discoveries endpoints = %v, want both kept (held by the brake)", got)
	}
}

func TestProcessEndpointMissingOneCycleIsKept(t *testing.T) {
	f, srv := newFakeBridge(t)
	c := newTestClient(srv, true, false)
	if err := c.Process([]core.Service{web, api}); err != nil {
		t.Fatal(err)
	}
	f.takeCalls()
	_ = c.Process([]core.Service{api})
	if got := f.takeCalls(); len(got) != 0 {
		t.Errorf("an endpoint missing for one cycle was deleted at once: %v", got)
	}
	_ = c.Process([]core.Service{api})
	if got, want := f.takeCalls(), []string{"DELETE Infrastructure/web-web"}; !reflect.DeepEqual(got, want) {
		t.Errorf("second cycle calls = %v, want %v", got, want)
	}
}

func TestProcessCleanupDisabledNeverDeletes(t *testing.T) {
	f, srv := newFakeBridge(t)
	c := newTestClient(srv, true, false)
	c.cfg.Cleanup = false // GATUS_CLEANUP=false
	c.guard.Force = true
	if err := c.Process([]core.Service{web, api}); err != nil {
		t.Fatal(err)
	}
	f.takeCalls()
	for range 3 {
		if err := c.Process(nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.takeCalls(); len(got) != 0 {
		t.Errorf("calls = %v, want none with cleanup off", got)
	}
	if got := f.state(); len(got) != 2 {
		t.Errorf("endpoints = %v, want both kept", got)
	}
}

// stored returns what the bridge holds for group/name.
func (f *fakeBridge) stored(group, name string) GatusEndpoint {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.endpoints[endpointKey{group, name}]
}

// The README documents body, insecure and ui.description, so each must reach the bridge and a
// label-only change must replace the endpoint. The fake drops them like gatus-api-bridge does
// (its Endpoint struct has no body/client/ui), so these fail until the bridge stores them and
// sameEndpoint compares them.
func TestUnstoredFieldsReachTheBridge(t *testing.T) {
	cases := []struct {
		label, value string
		check        func(GatusEndpoint) bool
	}{
		{"mesh.gatus.body", "ping", func(e GatusEndpoint) bool { return e.Body == "ping" }},
		{"mesh.gatus.insecure", "true", func(e GatusEndpoint) bool { return e.Client != nil && e.Client.Insecure }},
		{"mesh.gatus.ui.description", "Web", func(e GatusEndpoint) bool { return e.UI != nil && e.UI.Description == "Web" }},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			f, srv := newFakeBridge(t)
			c := newTestClient(srv, true, false)
			if err := c.Process([]core.Service{web}); err != nil {
				t.Fatal(err)
			}
			f.takeCalls()

			changed := svc("web", map[string]string{
				"traefik.http.routers.web.rule": "Host(`web.example.com`)",
				tc.label:                        tc.value,
			})
			if err := c.Process([]core.Service{changed}); err != nil {
				t.Fatal(err)
			}
			want := []string{"DELETE Infrastructure/web-web", "POST Infrastructure/web-web"}
			if got := f.takeCalls(); !reflect.DeepEqual(got, want) {
				t.Errorf("label-only change: calls = %v, want %v", got, want)
			}
			if got := f.stored("Infrastructure", "web-web"); !tc.check(got) {
				t.Errorf("bridge stored %+v, want %s=%q applied", got, tc.label, tc.value)
			}
		})
	}
}

// An unchanged endpoint carrying those labels must not be replaced on later syncs, including
// after a restart that reloads state from the bridge.
func TestUnstoredFieldsDoNotChurn(t *testing.T) {
	labelled := svc("web", map[string]string{
		"traefik.http.routers.web.rule": "Host(`web.example.com`)",
		"mesh.gatus.body":               "ping",
		"mesh.gatus.insecure":           "true",
		"mesh.gatus.ui.description":     "Web",
	})
	f, srv := newFakeBridge(t)
	if err := newTestClient(srv, true, false).Process([]core.Service{labelled}); err != nil {
		t.Fatal(err)
	}
	f.takeCalls()

	restarted := newTestClient(srv, true, false)
	for i := range 3 {
		if err := restarted.Process([]core.Service{labelled}); err != nil {
			t.Fatal(err)
		}
		var want []string
		if i == 0 {
			want = []string{"GET"}
		}
		if got := f.takeCalls(); !reflect.DeepEqual(got, want) {
			t.Errorf("sync %d: calls = %v, want %v", i, got, want)
		}
	}
}
