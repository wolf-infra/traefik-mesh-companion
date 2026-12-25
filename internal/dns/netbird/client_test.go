package netbird

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

var (
	zoneExample = Zone{ID: "z1", Name: "example.com"}
	zoneSub     = Zone{ID: "z2", Name: "sub.example.com"}
	zoneOther   = Zone{ID: "z3", Name: "other.org"}
)

func hosts(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func TestNew(t *testing.T) {
	t.Run("missing config is an error", func(t *testing.T) {
		t.Setenv("NETBIRD_API_TOKEN", "")
		t.Setenv("NETBIRD_TARGET_IP", "")
		if c, err := New(&config.Pipeline{}, nil, 0, false); c != nil || err == nil {
			t.Errorf("New() = %+v, %v; want an error", c, err)
		}
	})
	t.Run("valid config builds a client", func(t *testing.T) {
		t.Setenv("NETBIRD_API_TOKEN", "tok")
		t.Setenv("NETBIRD_TARGET_IP", "10.0.0.1")
		t.Setenv("NETBIRD_API_URL", "")
		exec := core.NewExecutor(true)
		p := &config.Pipeline{Cleanup: true}
		c, err := New(p, exec, time.Hour, true)
		if err != nil {
			t.Fatalf("New() = %v", err)
		}
		if c.pipelineCfg != p || c.exec != exec || c.httpClient == nil || c.zoneMap == nil || c.owned == nil || c.resync != time.Hour || c.now == nil || !c.guard.Force {
			t.Errorf("client not wired: %+v", c)
		}
		if c.nbCfg.APIURL != "https://api.netbird.io/api" {
			t.Errorf("APIURL = %q", c.nbCfg.APIURL)
		}
	})
}

func TestName(t *testing.T) {
	if got := (&Client{}).Name(); got != "NetBird" {
		t.Errorf("Name() = %q", got)
	}
}

func TestInit(t *testing.T) {
	t.Run("loads zones by name", func(t *testing.T) {
		_, srv := newFakeNetBird(t, zoneExample, zoneOther)
		c := newTestClient(t, srv, config.Pipeline{}, false)
		want := map[string]string{"example.com": "z1", "other.org": "z3"}
		if !reflect.DeepEqual(c.zoneMap, want) {
			t.Errorf("zoneMap = %v, want %v", c.zoneMap, want)
		}
	})
	t.Run("no zones", func(t *testing.T) {
		_, srv := newFakeNetBird(t)
		c := newTestClient(t, srv, config.Pipeline{}, false)
		if len(c.zoneMap) != 0 {
			t.Errorf("zoneMap = %v, want empty", c.zoneMap)
		}
	})

	failures := []struct {
		name  string
		setup func(f *fakeNetBird, c *Client, srv *httptest.Server)
	}{
		{"wrong token is rejected", func(_ *fakeNetBird, c *Client, _ *httptest.Server) { c.nbCfg.Token = "wrong" }},
		{"server error", func(f *fakeNetBird, _ *Client, _ *httptest.Server) { f.fail["GET /dns/zones"] = 500 }},
		{"malformed JSON", func(f *fakeNetBird, _ *Client, _ *httptest.Server) { f.badJSON["GET /dns/zones"] = true }},
		{"unreachable API", func(_ *fakeNetBird, _ *Client, srv *httptest.Server) { srv.Close() }},
		{"invalid URL", func(_ *fakeNetBird, c *Client, _ *httptest.Server) { c.nbCfg.APIURL = "http://bad\x7f" }},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeNetBird(t, zoneExample)
			c := &Client{
				nbCfg:      &Config{Token: testToken, APIURL: srv.URL, Target: "10.0.0.1"},
				httpClient: srv.Client(),
				zoneMap:    map[string]string{},
			}
			tc.setup(f, c, srv)
			if err := c.Init(); err == nil {
				t.Error("Init() = nil, want error")
			}
			if len(c.zoneMap) != 0 {
				t.Errorf("zoneMap = %v, want empty after failure", c.zoneMap)
			}
		})
	}
}

func TestSync(t *testing.T) {
	stale := Record{ID: "r9", Name: "gone.example.com", Type: "A", Content: "10.0.0.1"}

	tests := []struct {
		name       string
		zones      []Zone
		existing   map[string][]Record
		owned      []string // record IDs this process created or adopted before the sync
		active     map[string]bool
		ignored    map[string]bool
		cleanup    bool
		dryRun     bool
		wantState  []string
		wantWrites []string
		wantReads  []string // record listings only
	}{
		{
			name:       "creates a missing record",
			zones:      []Zone{zoneExample},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=10.0.0.1(A)"},
			wantWrites: []string{"POST /dns/zones/z1/records"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:       "updates a record it owns pointing elsewhere",
			zones:      []Zone{zoneExample},
			existing:   map[string][]Record{"z1": {{ID: "r1", Name: "app.example.com", Type: "A", Content: "10.9.9.9"}}},
			owned:      []string{"r1"},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=10.0.0.1(A)"},
			wantWrites: []string{"PUT /dns/zones/z1/records/r1"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:      "leaves a correct record alone",
			zones:     []Zone{zoneExample},
			existing:  map[string][]Record{"z1": {{ID: "r1", Name: "app.example.com", Type: "A", Content: "10.0.0.1"}}},
			active:    hosts("app.example.com"),
			wantState: []string{"z1/app.example.com=10.0.0.1(A)"},
			wantReads: []string{"GET /dns/zones/z1/records"},
		},
		{
			name:  "records of other types sharing the name are left alone",
			zones: []Zone{zoneExample},
			existing: map[string][]Record{"z1": {
				{ID: "t1", Name: "app.example.com", Type: "TXT", Content: "v=verify"},
			}},
			active:     hosts("app.example.com"),
			cleanup:    true,
			wantState:  []string{"z1/app.example.com=10.0.0.1(A)", "z1/app.example.com=v=verify(TXT)"},
			wantWrites: []string{"POST /dns/zones/z1/records"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:       "a CNAME it owns for the host is replaced by an A record",
			zones:      []Zone{zoneExample},
			existing:   map[string][]Record{"z1": {{ID: "c1", Name: "app.example.com", Type: "CNAME", Content: "10.0.0.1"}}},
			owned:      []string{"c1"},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=10.0.0.1(A)"},
			wantWrites: []string{"PUT /dns/zones/z1/records/c1"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:  "a correct A record next to a manual AAAA is left alone",
			zones: []Zone{zoneExample},
			existing: map[string][]Record{"z1": {
				{ID: "aaaa", Name: "app.example.com", Type: "AAAA", Content: "fd00::1"},
				{ID: "a", Name: "app.example.com", Type: "A", Content: "10.0.0.1"},
			}},
			active:    hosts("app.example.com"),
			wantState: []string{"z1/app.example.com=10.0.0.1(A)", "z1/app.example.com=fd00::1(AAAA)"},
			wantReads: []string{"GET /dns/zones/z1/records"},
		},
		{
			name:       "a manual AAAA is never turned into the A record",
			zones:      []Zone{zoneExample},
			existing:   map[string][]Record{"z1": {{ID: "aaaa", Name: "app.example.com", Type: "AAAA", Content: "fd00::1"}}},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=10.0.0.1(A)", "z1/app.example.com=fd00::1(AAAA)"},
			wantWrites: []string{"POST /dns/zones/z1/records"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:      "ignored host in its own zone still gets that zone read",
			zones:     []Zone{zoneExample, zoneOther},
			ignored:   hosts("keep.other.org"),
			wantReads: []string{"GET /dns/zones/z3/records"},
		},
		{
			name:   "host outside every zone is skipped",
			zones:  []Zone{zoneExample},
			active: hosts("app.unknown.net"),
		},
		{
			name:   "look-alike domain does not match the zone",
			zones:  []Zone{zoneExample},
			active: hosts("notexample.com", "app.notexample.com"),
		},
		{
			name:       "zone apex matches its zone",
			zones:      []Zone{zoneExample},
			active:     hosts("example.com"),
			wantState:  []string{"z1/example.com=10.0.0.1(A)"},
			wantWrites: []string{"POST /dns/zones/z1/records"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:       "nested zones: host goes to the most specific zone",
			zones:      []Zone{zoneExample, zoneSub},
			active:     hosts("a.sub.example.com", "b.example.com"),
			wantState:  []string{"z1/b.example.com=10.0.0.1(A)", "z2/a.sub.example.com=10.0.0.1(A)"},
			wantWrites: []string{"POST /dns/zones/z1/records", "POST /dns/zones/z2/records"},
			wantReads:  []string{"GET /dns/zones/z1/records", "GET /dns/zones/z2/records"},
		},
		{
			name:       "hosts spread over several zones",
			zones:      []Zone{zoneExample, zoneOther},
			active:     hosts("a.example.com", "b.other.org"),
			wantState:  []string{"z1/a.example.com=10.0.0.1(A)", "z3/b.other.org=10.0.0.1(A)"},
			wantWrites: []string{"POST /dns/zones/z1/records", "POST /dns/zones/z3/records"},
			wantReads:  []string{"GET /dns/zones/z1/records", "GET /dns/zones/z3/records"},
		},
		{
			name:       "cleanup deletes a stale record we own",
			zones:      []Zone{zoneExample},
			existing:   map[string][]Record{"z1": {stale}},
			owned:      []string{"r9"},
			active:     hosts(),
			cleanup:    true,
			wantWrites: []string{"DELETE /dns/zones/z1/records/r9"},
			wantReads:  []string{"GET /dns/zones/z1/records"},
		},
		{
			name:      "cleanup keeps ignored hosts",
			zones:     []Zone{zoneExample},
			existing:  map[string][]Record{"z1": {stale}},
			owned:     []string{"r9"},
			ignored:   hosts("gone.example.com"),
			cleanup:   true,
			wantState: []string{"z1/gone.example.com=10.0.0.1(A)"},
			wantReads: []string{"GET /dns/zones/z1/records"},
		},
		{
			name:  "cleanup keeps records it does not own, even ones pointing at the target",
			zones: []Zone{zoneExample},
			existing: map[string][]Record{"z1": {
				{ID: "r1", Name: "elsewhere.example.com", Type: "A", Content: "192.168.1.1"},
				{ID: "r2", Name: "cname.example.com", Type: "CNAME", Content: "10.0.0.1"},
				{ID: "r3", Name: "manual.example.com", Type: "A", Content: "10.0.0.1"}, // made by hand
			}},
			cleanup: true,
			wantState: []string{
				"z1/cname.example.com=10.0.0.1(CNAME)",
				"z1/elsewhere.example.com=192.168.1.1(A)",
				"z1/manual.example.com=10.0.0.1(A)",
			},
			wantReads: []string{"GET /dns/zones/z1/records"},
		},
		{
			name:      "without cleanup, stale records stay and idle zones are not read",
			zones:     []Zone{zoneExample, zoneOther},
			existing:  map[string][]Record{"z1": {stale}},
			active:    hosts(),
			wantState: []string{"z1/gone.example.com=10.0.0.1(A)"},
		},
		{
			name:      "with cleanup, every zone is read even without hosts",
			zones:     []Zone{zoneExample, zoneOther},
			cleanup:   true,
			wantReads: []string{"GET /dns/zones/z1/records", "GET /dns/zones/z3/records"},
		},
		{
			name:     "dry run writes nothing",
			zones:    []Zone{zoneExample},
			existing: map[string][]Record{"z1": {stale, {ID: "r1", Name: "app.example.com", Type: "A", Content: "10.9.9.9"}}},
			owned:    []string{"r1", "r9"},
			active:   hosts("app.example.com", "new.example.com"),
			cleanup:  true,
			dryRun:   true,
			wantState: []string{
				"z1/app.example.com=10.9.9.9(A)",
				"z1/gone.example.com=10.0.0.1(A)",
			},
			wantReads: []string{"GET /dns/zones/z1/records"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeNetBird(t, tc.zones...)
			for z, recs := range tc.existing {
				f.records[z] = append([]Record(nil), recs...)
			}
			c := newTestClient(t, srv, config.Pipeline{}, tc.dryRun)
			for _, id := range tc.owned {
				c.owned[id] = true
			}
			// Stale records are deleted on their second sync in a row: a dry-run sync starts the
			// grace period without writing. The brake is tested apart.
			c.guard.Force = true
			c.exec.DryRun = true
			_ = c.Sync(tc.active, tc.ignored, "10.0.0.1", tc.cleanup)
			c.exec.DryRun = tc.dryRun
			f.resetCalls()

			if err := c.Sync(tc.active, tc.ignored, "10.0.0.1", tc.cleanup); err != nil {
				t.Fatalf("Sync() = %v", err)
			}
			if got := f.state(); !reflect.DeepEqual(got, tc.wantState) {
				t.Errorf("records = %v, want %v", got, tc.wantState)
			}
			if got := f.writeCalls(); !reflect.DeepEqual(got, tc.wantWrites) {
				t.Errorf("writes = %v, want %v", got, tc.wantWrites)
			}
			if got := f.readCalls(); !reflect.DeepEqual(got, tc.wantReads) {
				t.Errorf("reads = %v, want %v", got, tc.wantReads)
			}
		})
	}
}

func TestSyncErrors(t *testing.T) {
	existing := []Record{
		{ID: "r1", Name: "app.example.com", Type: "A", Content: "10.9.9.9"},
		{ID: "r9", Name: "gone.example.com", Type: "A", Content: "10.0.0.1"},
	}
	tests := []struct {
		name  string
		setup func(f *fakeNetBird, c *Client, srv *httptest.Server)
	}{
		{"listing records fails", func(f *fakeNetBird, _ *Client, _ *httptest.Server) {
			f.fail["GET /dns/zones/z1/records"] = 500
		}},
		{"listing records returns malformed JSON", func(f *fakeNetBird, _ *Client, _ *httptest.Server) {
			f.badJSON["GET /dns/zones/z1/records"] = true
		}},
		{"create fails", func(f *fakeNetBird, _ *Client, _ *httptest.Server) {
			f.fail["POST /dns/zones/z1/records"] = 500
		}},
		{"update fails", func(f *fakeNetBird, _ *Client, _ *httptest.Server) {
			f.fail["PUT /dns/zones/z1/records/r1"] = 500
		}},
		{"delete fails", func(f *fakeNetBird, _ *Client, _ *httptest.Server) {
			f.fail["DELETE /dns/zones/z1/records/r9"] = 500
		}},
		{"API unreachable", func(_ *fakeNetBird, _ *Client, srv *httptest.Server) {
			srv.Close()
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeNetBird(t, zoneExample)
			f.records["z1"] = append([]Record(nil), existing...)
			c := newTestClient(t, srv, config.Pipeline{}, false)
			c.owned["r1"], c.owned["r9"] = true, true
			tc.setup(f, c, srv)
			c.guard.Force = true
			_ = c.Sync(hosts("app.example.com", "new.example.com"), nil, "10.0.0.1", true) // a stale record is deleted on its second sync
			if err := c.Sync(hosts("app.example.com", "new.example.com"), nil, "10.0.0.1", true); err == nil {
				t.Error("Sync() = nil, want error")
			}
		})
	}

	t.Run("a failing zone does not stop the others", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample, zoneOther)
		c := newTestClient(t, srv, config.Pipeline{}, false)
		f.fail["GET /dns/zones/z1/records"] = 500
		if err := c.Sync(hosts("a.example.com", "b.other.org"), nil, "10.0.0.1", false); err == nil {
			t.Error("Sync() = nil, want error")
		}
		if got, want := f.state(), []string{"z3/b.other.org=10.0.0.1(A)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	t.Run("a failing write does not stop the other writes", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		f.records["z1"] = append([]Record(nil), existing...)
		c := newTestClient(t, srv, config.Pipeline{}, false)
		c.owned["r1"], c.owned["r9"] = true, true
		f.fail["PUT /dns/zones/z1/records/r1"] = 500
		c.guard.Force = true
		_ = c.Sync(hosts("app.example.com", "new.example.com"), nil, "10.0.0.1", true)
		_ = c.Sync(hosts("app.example.com", "new.example.com"), nil, "10.0.0.1", true)
		want := []string{"z1/app.example.com=10.9.9.9(A)", "z1/new.example.com=10.0.0.1(A)"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})
}

func TestSyncOwnership(t *testing.T) {
	t.Run("two instances sharing a target never delete each other's records", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		roma := newTestClient(t, srv, config.Pipeline{}, false)
		firenze := newTestClient(t, srv, config.Pipeline{}, false)

		for i := range 2 { // the second round is a resync: nothing may change
			if err := roma.Sync(hosts("a.example.com"), nil, "10.0.0.1", true); err != nil {
				t.Fatalf("round %d: roma: %v", i, err)
			}
			if err := firenze.Sync(hosts("b.example.com"), nil, "10.0.0.1", true); err != nil {
				t.Fatalf("round %d: firenze: %v", i, err)
			}
		}
		if got, want := f.state(), []string{"z1/a.example.com=10.0.0.1(A)", "z1/b.example.com=10.0.0.1(A)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}

		// What roma created is still roma's to remove (on its second missing sync; the brake is
		// tested apart).
		roma.guard.Force = true
		for range 2 {
			if err := roma.Sync(hosts(), nil, "10.0.0.1", true); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.state(), []string{"z1/b.example.com=10.0.0.1(A)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("after roma dropped its host: records = %v, want %v", got, want)
		}
	})

	t.Run("an unowned record matching what it wants is adopted without a write", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		f.records["z1"] = []Record{{ID: "r1", Name: "app.example.com", Type: "A", Content: "10.0.0.1"}}
		c := newTestClient(t, srv, config.Pipeline{}, false)
		f.resetCalls()

		if err := c.Sync(hosts("app.example.com"), nil, "10.0.0.1", true); err != nil {
			t.Fatal(err)
		}
		if w := f.writeCalls(); len(w) != 0 {
			t.Errorf("writes = %v, want none", w)
		}
		// Adopted, so it is cleaned up once the host stays away.
		c.guard.Force = true
		for range 2 {
			if err := c.Sync(hosts(), nil, "10.0.0.1", true); err != nil {
				t.Fatal(err)
			}
		}
		if got := f.state(); len(got) != 0 {
			t.Errorf("records = %v, want the adopted record deleted", got)
		}
	})

	t.Run("an unowned record pointing elsewhere is reported, not changed", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		f.records["z1"] = []Record{{ID: "r1", Name: "app.example.com", Type: "A", Content: "10.9.9.9"}}
		c := newTestClient(t, srv, config.Pipeline{}, false)
		f.resetCalls()

		err := c.Sync(hosts("app.example.com"), nil, "10.0.0.1", true)
		if err == nil || !strings.Contains(err.Error(), "app.example.com") || !strings.Contains(err.Error(), "10.9.9.9") {
			t.Errorf("Sync() = %v, want an error naming the host and the record in the way", err)
		}
		if w := f.writeCalls(); len(w) != 0 {
			t.Errorf("writes = %v, want none", w)
		}
	})
}

func svc(name string, labels map[string]string) core.Service {
	return traefik.ServiceFromLabels(name, labels)
}

func TestProcess(t *testing.T) {
	web := svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)"})
	api := svc("api", map[string]string{"traefik.http.routers.api.rule": "Host(`api.example.com`)"})
	apiIgnored := svc("api", map[string]string{
		"traefik.http.routers.api.rule": "Host(`api.example.com`)",
		"mesh.managed":                  "false",
	})

	t.Run("without config it does nothing", func(t *testing.T) {
		if err := (&Client{}).Process([]core.Service{web}); err != nil {
			t.Errorf("Process() = %v", err)
		}
	})

	t.Run("syncs once, then only when hosts change", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		c := newTestClient(t, srv, config.Pipeline{}, false)

		steps := []struct {
			name       string
			services   []core.Service
			wantSync   bool
			wantWrites int
		}{
			{"first run creates web", []core.Service{web}, true, 1},
			{"same input makes no calls", []core.Service{web}, false, 0},
			{"new host is created", []core.Service{web, api}, true, 1},
			{"marking a host ignored triggers a sync", []core.Service{web, apiIgnored}, true, 0},
			{"same input again makes no calls", []core.Service{web, apiIgnored}, false, 0},
		}
		for _, s := range steps {
			f.resetCalls()
			if err := c.Process(s.services); err != nil {
				t.Fatalf("%s: Process() = %v", s.name, err)
			}
			if synced := len(f.readCalls()) > 0; synced != s.wantSync {
				t.Errorf("%s: synced = %v, want %v", s.name, synced, s.wantSync)
			}
			if got := len(f.writeCalls()); got != s.wantWrites {
				t.Errorf("%s: %d writes, want %d", s.name, got, s.wantWrites)
			}
		}
	})

	t.Run("a failed sync is retried on the next run", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		c := newTestClient(t, srv, config.Pipeline{}, false)
		f.fail["POST /dns/zones/z1/records"] = 503

		if err := c.Process([]core.Service{web}); err == nil {
			t.Fatal("Process() = nil, want error while the API fails")
		}
		delete(f.fail, "POST /dns/zones/z1/records")
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatalf("Process() = %v", err)
		}
		if got, want := f.state(), []string{"z1/web.example.com=10.0.0.1(A)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	t.Run("applies the pipeline filter", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		p := config.Pipeline{FilterLabel: "mesh.dns.scope", FilterValue: "internal"}
		c := newTestClient(t, srv, p, false)
		tagged := svc("tagged", map[string]string{
			"traefik.http.routers.t.rule": "Host(`tagged.example.com`)",
			"mesh.dns.scope":              "internal",
		})
		if err := c.Process([]core.Service{web, tagged}); err != nil {
			t.Fatal(err)
		}
		if got, want := f.state(), []string{"z1/tagged.example.com=10.0.0.1(A)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	t.Run("passes target and cleanup from config", func(t *testing.T) {
		f, srv := newFakeNetBird(t, zoneExample)
		f.records["z1"] = []Record{{ID: "r9", Name: "gone.example.com", Type: "A", Content: "10.0.0.1"}}
		c := newTestClient(t, srv, config.Pipeline{Cleanup: true}, false)
		c.owned["r9"] = true
		// The stale record goes on the second run: same hosts, but a deletion is pending.
		for range 2 {
			if err := c.Process([]core.Service{web}); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.state(), []string{"z1/web.example.com=10.0.0.1(A)"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})
}

func TestProcessResync(t *testing.T) {
	services := []core.Service{
		svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)"}),
		svc("other", map[string]string{"traefik.http.routers.o.rule": "Host(`web.other.org`)"}),
	}

	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{}, false)
	clock := time.Unix(0, 0)
	c.now = func() time.Time { return clock }
	c.lastResync = clock
	c.resync = time.Hour

	if err := c.Process(services); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.records["z1"] = nil // deleted by hand in the dashboard
	f.zones = append(f.zones, zoneOther)
	f.mu.Unlock()

	clock = clock.Add(59 * time.Minute)
	if err := c.Process(services); err != nil {
		t.Fatal(err)
	}
	if got := f.state(); len(got) != 0 {
		t.Fatalf("before the interval: records = %v, want none (no sync)", got)
	}

	clock = clock.Add(time.Minute)
	if err := c.Process(services); err != nil {
		t.Fatal(err)
	}
	want := []string{"z1/web.example.com=10.0.0.1(A)", "z3/web.other.org=10.0.0.1(A)"}
	if got := f.state(); !reflect.DeepEqual(got, want) {
		t.Errorf("after the interval: records = %v, want %v (deleted record repaired, new zone used)", got, want)
	}

	// A failed zone reload keeps the previous zones and still resyncs.
	f.mu.Lock()
	f.fail["GET /dns/zones"] = 500
	f.records = map[string][]Record{}
	f.mu.Unlock()
	clock = clock.Add(time.Hour)
	if err := c.Process(services); err != nil {
		t.Fatal(err)
	}
	if got := f.state(); !reflect.DeepEqual(got, want) {
		t.Errorf("after a failed zone reload: records = %v, want %v", got, want)
	}
}

// manyServices returns n services web0..web(n-1).example.com.
func manyServices(n int) []core.Service {
	var out []core.Service
	for i := range n {
		name := fmt.Sprintf("web%d", i)
		out = append(out, svc(name, map[string]string{"traefik.http.routers." + name + ".rule": "Host(`" + name + ".example.com`)"}))
	}
	return out
}

func TestProcessEmptyDiscoveryKeepsRecords(t *testing.T) {
	// A filter typo, the wrong socket or a CRD gone looks like this; it must not wipe the zone.
	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{Cleanup: true}, false)
	if err := c.Process(manyServices(3)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = c.Process(nil)
	}
	if got := len(f.state()); got != 3 {
		t.Errorf("after empty discoveries %d of 3 records remain, want 3 (held by the brake)", got)
	}
}

func TestProcessLargeDropIsHeldThenDeleted(t *testing.T) {
	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{Cleanup: true}, false)
	now := time.Unix(1_000_000, 0)
	c.guard.Now = func() time.Time { return now }
	if err := c.Process(manyServices(25)); err != nil {
		t.Fatal(err)
	}
	// The host set stays the same from here on: Process must keep syncing while deletions wait.
	for range 3 {
		_ = c.Process(manyServices(5))
	}
	if got := len(f.state()); got != 25 {
		t.Fatalf("20 of 25 hosts gone: %d records remain before the hold ends, want 25", got)
	}
	now = now.Add(10 * time.Minute)
	if err := c.Process(manyServices(5)); err != nil {
		t.Fatal(err)
	}
	if got := len(f.state()); got != 5 {
		t.Errorf("after the hold %d records remain, want 5", got)
	}
}

func TestProcessHostMissingOneCycleIsKept(t *testing.T) {
	// A recreated container misses one cycle; its record is deleted only if it stays gone.
	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{Cleanup: true}, false)
	all := manyServices(10)
	if err := c.Process(all); err != nil {
		t.Fatal(err)
	}
	f.resetCalls()
	_ = c.Process(all[1:])
	if got := f.writeCalls(); len(got) != 0 {
		t.Errorf("a host missing for one cycle was deleted at once: %v", got)
	}
	_ = c.Process(all[1:])
	if got := f.state(); len(got) != 9 || slices.Contains(got, "z1/web0.example.com=10.0.0.1(A)") {
		t.Errorf("after the second cycle records = %v, want web0 deleted", got)
	}
}
