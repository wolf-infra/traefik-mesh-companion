package cloudflare

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

const tunnel = "tunnel.example.net"

var (
	zoneExample = fakeZone{ID: "z1", Name: "example.com"}
	zoneSub     = fakeZone{ID: "z2", Name: "sub.example.com"}
	zoneOther   = fakeZone{ID: "z3", Name: "other.org"}
)

func hosts(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

func cname(id, name, content string) fakeRecord {
	return fakeRecord{ID: id, Type: "CNAME", Name: name, Content: content, TTL: 1}
}

// owned marks r as created by the test client's owner.
func owned(r fakeRecord) fakeRecord {
	r.Comment = "managed-by: " + testOwner
	return r
}

func TestNew(t *testing.T) {
	t.Run("missing config is an error", func(t *testing.T) {
		t.Setenv("CLOUDFLARE_API_TOKEN", "")
		t.Setenv("CLOUDFLARE_TARGET_DOMAIN", "")
		if c, err := New(&config.Pipeline{}, nil, 0, "tmc", false); c != nil || err == nil {
			t.Errorf("New() = %+v, %v; want an error", c, err)
		}
	})
	t.Run("valid config builds a client", func(t *testing.T) {
		t.Setenv("CLOUDFLARE_API_TOKEN", "tok")
		t.Setenv("CLOUDFLARE_TARGET_DOMAIN", tunnel)
		exec := core.NewExecutor(true)
		p := &config.Pipeline{}
		c, err := New(p, exec, time.Hour, "roma", true)
		if err != nil {
			t.Fatalf("New() = %v", err)
		}
		if c.pipelineCfg != p || c.exec != exec || c.zoneMap == nil || c.cfCfg.Target != tunnel || c.resync != time.Hour || c.now == nil || c.owner != "roma" || !c.guard.Force {
			t.Errorf("client not wired: %+v", c)
		}
	})
}

func TestName(t *testing.T) {
	if got := (&Client{}).Name(); got != "Cloudflare" {
		t.Errorf("Name() = %q", got)
	}
}

func TestInit(t *testing.T) {
	t.Run("loads zones by name", func(t *testing.T) {
		_, srv := newFakeCloudflare(t, zoneExample, zoneOther)
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		if want := map[string]string{"example.com": "z1", "other.org": "z3"}; !reflect.DeepEqual(c.zoneMap, want) {
			t.Errorf("zoneMap = %v, want %v", c.zoneMap, want)
		}
	})
	t.Run("loads every page of zones", func(t *testing.T) {
		var zones []fakeZone
		for i := range 120 {
			zones = append(zones, fakeZone{ID: fmt.Sprintf("z%d", i), Name: fmt.Sprintf("zone%d.com", i)})
		}
		_, srv := newFakeCloudflare(t, zones...)
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		if len(c.zoneMap) != 120 {
			t.Errorf("loaded %d zones, want 120", len(c.zoneMap))
		}
	})

	failures := []struct {
		name  string
		setup func(f *fakeCloudflare, c *Client, srv *httptest.Server)
	}{
		{"empty token is rejected by the API", func(_ *fakeCloudflare, c *Client, _ *httptest.Server) { c.cfCfg.Token = "" }},
		{"wrong token is rejected by the API", func(_ *fakeCloudflare, c *Client, _ *httptest.Server) { c.cfCfg.Token = "wrong" }},
		{"server error", func(f *fakeCloudflare, _ *Client, _ *httptest.Server) { f.fail["GET /zones"] = 500 }},
		{"malformed JSON", func(f *fakeCloudflare, _ *Client, _ *httptest.Server) { f.badJSON["GET /zones"] = true }},
		{"unreachable API", func(_ *fakeCloudflare, _ *Client, srv *httptest.Server) { srv.Close() }},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCloudflare(t, zoneExample)
			c := &Client{cfCfg: &Config{Token: testToken, Target: tunnel}, zoneMap: map[string]string{}, http: srv.Client(), baseURL: srv.URL}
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
	stale := owned(cname("r9", "gone.example.com", tunnel))

	tests := []struct {
		name       string
		zones      []fakeZone
		existing   map[string][]fakeRecord
		target     string
		active     map[string]bool
		ignored    map[string]bool
		cleanup    bool
		dryRun     bool
		wantState  []string
		wantWrites []string
		wantReads  []string
	}{
		{
			name:       "hostname target creates a proxied CNAME",
			zones:      []fakeZone{zoneExample},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"},
			wantWrites: []string{"POST /zones/z1/dns_records"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:       "IPv4 target creates an A record",
			zones:      []fakeZone{zoneExample},
			target:     "203.0.113.7",
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=203.0.113.7(A)+proxy[managed-by: tmc]"},
			wantWrites: []string{"POST /zones/z1/dns_records"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:       "IPv6 target creates an AAAA record",
			zones:      []fakeZone{zoneExample},
			target:     "2001:db8::1",
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=2001:db8::1(AAAA)+proxy[managed-by: tmc]"},
			wantWrites: []string{"POST /zones/z1/dns_records"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:       "updates a CNAME it owns pointing elsewhere",
			zones:      []fakeZone{zoneExample},
			existing:   map[string][]fakeRecord{"z1": {owned(cname("r1", "app.example.com", "old.example.net"))}},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"},
			wantWrites: []string{"PATCH /zones/z1/dns_records/r1"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:       "switches an A record to a CNAME when the target becomes a hostname",
			zones:      []fakeZone{zoneExample},
			existing:   map[string][]fakeRecord{"z1": {owned(fakeRecord{ID: "r1", Type: "A", Name: "app.example.com", Content: "203.0.113.7"})}},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"},
			wantWrites: []string{"PATCH /zones/z1/dns_records/r1"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:   "a correct A record next to a manual AAAA is left alone",
			zones:  []fakeZone{zoneExample},
			target: "203.0.113.10",
			existing: map[string][]fakeRecord{"z1": {
				{ID: "aaaa", Type: "AAAA", Name: "app.example.com", Content: "2001:db8::1"},
				owned(fakeRecord{ID: "a", Type: "A", Name: "app.example.com", Content: "203.0.113.10"}),
			}},
			active:    hosts("app.example.com"),
			wantState: []string{"z1/app.example.com=2001:db8::1(AAAA)", "z1/app.example.com=203.0.113.10(A)[managed-by: tmc]"},
			wantReads: []string{"GET /zones/z1/dns_records"},
		},
		{
			name:       "a manual AAAA is never turned into the A record",
			zones:      []fakeZone{zoneExample},
			target:     "203.0.113.10",
			existing:   map[string][]fakeRecord{"z1": {{ID: "aaaa", Type: "AAAA", Name: "app.example.com", Content: "2001:db8::1"}}},
			active:     hosts("app.example.com"),
			wantState:  []string{"z1/app.example.com=2001:db8::1(AAAA)", "z1/app.example.com=203.0.113.10(A)+proxy[managed-by: tmc]"},
			wantWrites: []string{"POST /zones/z1/dns_records"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:      "leaves a correct record alone, even if proxying was turned off by hand",
			zones:     []fakeZone{zoneExample},
			existing:  map[string][]fakeRecord{"z1": {owned(cname("r1", "app.example.com", tunnel))}},
			active:    hosts("app.example.com"),
			wantState: []string{"z1/app.example.com=tunnel.example.net(CNAME)[managed-by: tmc]"},
			wantReads: []string{"GET /zones/z1/dns_records"},
		},
		{
			name:  "records of other types sharing the name are left alone",
			zones: []fakeZone{zoneExample},
			existing: map[string][]fakeRecord{"z1": {
				{ID: "t1", Type: "TXT", Name: "app.example.com", Content: "v=verify"},
				{ID: "m1", Type: "MX", Name: "app.example.com", Content: "mail.example.com"},
			}},
			active:  hosts("app.example.com"),
			cleanup: true,
			wantState: []string{
				"z1/app.example.com=mail.example.com(MX)",
				"z1/app.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]",
				"z1/app.example.com=v=verify(TXT)",
			},
			wantWrites: []string{"POST /zones/z1/dns_records"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:   "host outside every zone is skipped",
			zones:  []fakeZone{zoneExample},
			active: hosts("app.unknown.net", "notexample.com"),
		},
		{
			name:       "nested zones: host goes to the most specific zone",
			zones:      []fakeZone{zoneExample, zoneSub},
			active:     hosts("a.sub.example.com", "b.example.com"),
			wantState:  []string{"z1/b.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]", "z2/a.sub.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"},
			wantWrites: []string{"POST /zones/z1/dns_records", "POST /zones/z2/dns_records"},
			wantReads:  []string{"GET /zones/z1/dns_records", "GET /zones/z2/dns_records"},
		},
		{
			name:       "cleanup deletes a stale record we own",
			zones:      []fakeZone{zoneExample},
			existing:   map[string][]fakeRecord{"z1": {stale}},
			cleanup:    true,
			wantWrites: []string{"DELETE /zones/z1/dns_records/r9"},
			wantReads:  []string{"GET /zones/z1/dns_records"},
		},
		{
			name:      "cleanup keeps ignored hosts",
			zones:     []fakeZone{zoneExample},
			existing:  map[string][]fakeRecord{"z1": {stale}},
			ignored:   hosts("gone.example.com"),
			cleanup:   true,
			wantState: []string{"z1/gone.example.com=tunnel.example.net(CNAME)[managed-by: tmc]"},
			wantReads: []string{"GET /zones/z1/dns_records"},
		},
		{
			name:  "cleanup keeps records it does not own, even ones pointing at the target",
			zones: []fakeZone{zoneExample},
			existing: map[string][]fakeRecord{"z1": {
				cname("r1", "blog.example.com", "ghost.io"),
				{ID: "r2", Type: "A", Name: "ip.example.com", Content: tunnel},
				cname("r3", "manual.example.com", tunnel), // a tunnel CNAME made by hand
				{ID: "r4", Type: "CNAME", Name: "peer.example.com", Content: tunnel, Comment: "managed-by: firenze"},
			}},
			cleanup: true,
			wantState: []string{
				"z1/blog.example.com=ghost.io(CNAME)",
				"z1/ip.example.com=tunnel.example.net(A)",
				"z1/manual.example.com=tunnel.example.net(CNAME)",
				"z1/peer.example.com=tunnel.example.net(CNAME)[managed-by: firenze]",
			},
			wantReads: []string{"GET /zones/z1/dns_records"},
		},
		{
			name:      "without cleanup, stale records stay and idle zones are not read",
			zones:     []fakeZone{zoneExample, zoneOther},
			existing:  map[string][]fakeRecord{"z1": {stale}},
			wantState: []string{"z1/gone.example.com=tunnel.example.net(CNAME)[managed-by: tmc]"},
		},
		{
			name:      "with cleanup, every zone is read even without hosts",
			zones:     []fakeZone{zoneExample, zoneOther},
			cleanup:   true,
			wantReads: []string{"GET /zones/z1/dns_records", "GET /zones/z3/dns_records"},
		},
		{
			name:      "ignored host in its own zone still gets that zone read",
			zones:     []fakeZone{zoneExample, zoneOther},
			ignored:   hosts("keep.other.org"),
			wantReads: []string{"GET /zones/z3/dns_records"},
		},
		{
			name:     "dry run writes nothing",
			zones:    []fakeZone{zoneExample},
			existing: map[string][]fakeRecord{"z1": {stale, owned(cname("r1", "app.example.com", "old.example.net"))}},
			active:   hosts("app.example.com", "new.example.com"),
			cleanup:  true,
			dryRun:   true,
			wantState: []string{
				"z1/app.example.com=old.example.net(CNAME)[managed-by: tmc]",
				"z1/gone.example.com=tunnel.example.net(CNAME)[managed-by: tmc]",
			},
			wantReads: []string{"GET /zones/z1/dns_records"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCloudflare(t, tc.zones...)
			for z, recs := range tc.existing {
				f.records[z] = append([]fakeRecord(nil), recs...)
			}
			target := tc.target
			if target == "" {
				target = tunnel
			}
			c := newTestClient(t, srv, target, config.Pipeline{}, tc.dryRun)
			// Stale records are deleted on their second sync in a row: a dry-run sync starts the
			// grace period without writing. The brake is tested apart.
			c.guard.Force = true
			c.exec.DryRun = true
			_ = c.Sync(tc.active, tc.ignored, target, tc.cleanup)
			c.exec.DryRun = tc.dryRun
			f.resetCalls()

			if err := c.Sync(tc.active, tc.ignored, target, tc.cleanup); err != nil {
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

func TestSyncReadsEveryPageOfRecords(t *testing.T) {
	f, srv := newFakeCloudflare(t, zoneExample)
	n := recordsPerPage + 1
	for i := range n {
		f.records["z1"] = append(f.records["z1"], owned(cname(fmt.Sprintf("r%d", i), fmt.Sprintf("h%d.example.com", i), tunnel)))
	}
	c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
	f.resetCalls()

	// One record more than a page: the last one is on page 2 and must be found, not created again.
	if err := c.Sync(hosts(fmt.Sprintf("h%d.example.com", n-1)), nil, tunnel, false); err != nil {
		t.Fatal(err)
	}
	if w := f.writeCalls(); len(w) != 0 {
		t.Errorf("writes = %v, want none", w)
	}
	if r := f.readCalls(); len(r) != 2 {
		t.Errorf("reads = %d, want 2 pages", len(r))
	}
}

func TestSyncErrors(t *testing.T) {
	existing := []fakeRecord{
		owned(cname("r1", "app.example.com", "old.example.net")),
		owned(cname("r9", "gone.example.com", tunnel)),
	}
	tests := []struct {
		name  string
		setup func(f *fakeCloudflare, srv *httptest.Server)
	}{
		{"listing records fails", func(f *fakeCloudflare, _ *httptest.Server) { f.fail["GET /zones/z1/dns_records"] = 400 }},
		{"listing records returns malformed JSON", func(f *fakeCloudflare, _ *httptest.Server) { f.badJSON["GET /zones/z1/dns_records"] = true }},
		{"create fails", func(f *fakeCloudflare, _ *httptest.Server) { f.fail["POST /zones/z1/dns_records"] = 400 }},
		{"update fails", func(f *fakeCloudflare, _ *httptest.Server) { f.fail["PATCH /zones/z1/dns_records/r1"] = 400 }},
		{"delete fails", func(f *fakeCloudflare, _ *httptest.Server) { f.fail["DELETE /zones/z1/dns_records/r9"] = 400 }},
		{"API unreachable", func(_ *fakeCloudflare, srv *httptest.Server) { srv.Close() }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCloudflare(t, zoneExample)
			f.records["z1"] = append([]fakeRecord(nil), existing...)
			c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
			tc.setup(f, srv)
			c.guard.Force = true
			_ = c.Sync(hosts("app.example.com", "new.example.com"), nil, tunnel, true) // a stale record is deleted on its second sync
			if err := c.Sync(hosts("app.example.com", "new.example.com"), nil, tunnel, true); err == nil {
				t.Error("Sync() = nil, want error")
			}
		})
	}

	t.Run("a failing zone does not stop the others", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample, zoneOther)
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		f.fail["GET /zones/z1/dns_records"] = 400
		if err := c.Sync(hosts("a.example.com", "b.other.org"), nil, tunnel, false); err == nil {
			t.Error("Sync() = nil, want error")
		}
		if got, want := f.state(), []string{"z3/b.other.org=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	t.Run("a failing write does not stop the other writes", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample)
		f.records["z1"] = append([]fakeRecord(nil), existing...)
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		f.fail["PATCH /zones/z1/dns_records/r1"] = 400
		c.guard.Force = true
		_ = c.Sync(hosts("app.example.com", "new.example.com"), nil, tunnel, true)
		_ = c.Sync(hosts("app.example.com", "new.example.com"), nil, tunnel, true)
		want := []string{"z1/app.example.com=old.example.net(CNAME)[managed-by: tmc]", "z1/new.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})
}

func TestSyncOwnership(t *testing.T) {
	t.Run("two instances sharing a target never delete each other's records", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample)
		roma := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		roma.owner = "roma"
		firenze := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		firenze.owner = "firenze"

		for i := range 2 { // the second round is a resync: nothing may change
			if err := roma.Sync(hosts("a.example.com"), nil, tunnel, true); err != nil {
				t.Fatalf("round %d: roma: %v", i, err)
			}
			if err := firenze.Sync(hosts("b.example.com"), nil, tunnel, true); err != nil {
				t.Fatalf("round %d: firenze: %v", i, err)
			}
		}
		want := []string{
			"z1/a.example.com=tunnel.example.net(CNAME)+proxy[managed-by: roma]",
			"z1/b.example.com=tunnel.example.net(CNAME)+proxy[managed-by: firenze]",
		}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	t.Run("an unowned record matching what it wants is adopted once, keeping its settings", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample)
		f.records["z1"] = []fakeRecord{cname("r1", "app.example.com", tunnel)} // not proxied
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		f.resetCalls()

		for range 2 {
			if err := c.Sync(hosts("app.example.com"), nil, tunnel, true); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.writeCalls(), []string{"PATCH /zones/z1/dns_records/r1"}; !reflect.DeepEqual(got, want) {
			t.Errorf("writes = %v, want %v", got, want)
		}
		if got, want := f.state(), []string{"z1/app.example.com=tunnel.example.net(CNAME)[managed-by: tmc]"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	blocked := []struct {
		name, wantErr string
		existing      fakeRecord
	}{
		{"a record of another owner blocking a create is reported", `owned by "firenze"`,
			fakeRecord{ID: "r1", Type: "CNAME", Name: "app.example.com", Content: tunnel, Comment: "managed-by: firenze"}},
		{"an unowned record pointing elsewhere is reported", "not managed by TMC",
			cname("r1", "app.example.com", "old.example.net")},
	}
	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeCloudflare(t, zoneExample)
			f.records["z1"] = []fakeRecord{tc.existing}
			c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
			f.resetCalls()
			before := f.state()

			err := c.Sync(hosts("app.example.com"), nil, tunnel, true)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "app.example.com") {
				t.Errorf("Sync() = %v, want an error naming the host and %q", err, tc.wantErr)
			}
			if w := f.writeCalls(); len(w) != 0 {
				t.Errorf("writes = %v, want none", w)
			}
			if got := f.state(); !reflect.DeepEqual(got, before) {
				t.Errorf("records = %v, want unchanged %v", got, before)
			}
		})
	}
}

func svc(name string, labels map[string]string) core.Service {
	return traefik.ServiceFromLabels(name, labels)
}

func TestProcess(t *testing.T) {
	public := svc("public", map[string]string{"traefik.http.routers.p.rule": "Host(`pub.example.com`)", "mesh.dns.external": "true"})
	private := svc("private", map[string]string{"traefik.http.routers.q.rule": "Host(`priv.example.com`)"})
	external := config.Pipeline{FilterLabel: "mesh.dns.external", FilterValue: "true"}

	t.Run("without config it does nothing", func(t *testing.T) {
		if err := (&Client{}).Process([]core.Service{public}); err != nil {
			t.Errorf("Process() = %v", err)
		}
	})

	t.Run("only publishes hosts selected by the external filter", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample)
		c := newTestClient(t, srv, tunnel, external, false)
		if err := c.Process([]core.Service{public, private}); err != nil {
			t.Fatal(err)
		}
		if got, want := f.state(), []string{"z1/pub.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})

	t.Run("syncs once, then only when hosts change", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample)
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		steps := []struct {
			services []core.Service
			wantSync bool
		}{
			{[]core.Service{public}, true},
			{[]core.Service{public}, false},
			{[]core.Service{public, private}, true},
			{[]core.Service{public, private}, false},
		}
		for i, s := range steps {
			f.resetCalls()
			if err := c.Process(s.services); err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			if synced := len(f.readCalls()) > 0; synced != s.wantSync {
				t.Errorf("step %d: synced = %v, want %v", i, synced, s.wantSync)
			}
		}
	})

	t.Run("a failed sync is retried on the next run", func(t *testing.T) {
		f, srv := newFakeCloudflare(t, zoneExample)
		c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
		f.fail["POST /zones/z1/dns_records"] = 400
		if err := c.Process([]core.Service{public}); err == nil {
			t.Fatal("Process() = nil, want error while the API fails")
		}
		delete(f.fail, "POST /zones/z1/dns_records")
		if err := c.Process([]core.Service{public}); err != nil {
			t.Fatal(err)
		}
		if got, want := f.state(), []string{"z1/pub.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"}; !reflect.DeepEqual(got, want) {
			t.Errorf("records = %v, want %v", got, want)
		}
	})
}

func TestProcessResync(t *testing.T) {
	services := []core.Service{
		svc("public", map[string]string{"traefik.http.routers.p.rule": "Host(`pub.example.com`)"}),
		svc("other", map[string]string{"traefik.http.routers.o.rule": "Host(`pub.other.org`)"}),
	}

	f, srv := newFakeCloudflare(t, zoneExample)
	c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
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
	want := []string{"z1/pub.example.com=tunnel.example.net(CNAME)+proxy[managed-by: tmc]", "z3/pub.other.org=tunnel.example.net(CNAME)+proxy[managed-by: tmc]"}
	if got := f.state(); !reflect.DeepEqual(got, want) {
		t.Errorf("after the interval: records = %v, want %v (deleted record repaired, new zone used)", got, want)
	}

	// A failed zone reload keeps the previous zones and still resyncs.
	f.mu.Lock()
	f.fail["GET /zones"] = 403
	f.records = map[string][]fakeRecord{}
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
	f, srv := newFakeCloudflare(t, zoneExample)
	c := newTestClient(t, srv, tunnel, config.Pipeline{Cleanup: true}, false)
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

func TestProcessLargeDropIsNotDeletedAtOnce(t *testing.T) {
	f, srv := newFakeCloudflare(t, zoneExample)
	c := newTestClient(t, srv, tunnel, config.Pipeline{Cleanup: true}, false)
	if err := c.Process(manyServices(25)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = c.Process(manyServices(5))
	}
	if got := len(f.state()); got != 25 {
		t.Errorf("after 20 of 25 hosts vanished %d records remain, want 25 until the hold ends", got)
	}
}

func TestProcessCleanupForceWipesAfterTheGrace(t *testing.T) {
	f, srv := newFakeCloudflare(t, zoneExample)
	c := newTestClient(t, srv, tunnel, config.Pipeline{Cleanup: true}, false)
	c.guard.Force = true // CLEANUP_FORCE
	if err := c.Process(manyServices(3)); err != nil {
		t.Fatal(err)
	}
	_ = c.Process(nil)
	if got := len(f.state()); got != 3 {
		t.Fatalf("after one empty discovery %d records remain, want 3: force keeps the grace period", got)
	}
	if err := c.Process(nil); err != nil {
		t.Fatal(err)
	}
	if got := f.state(); len(got) != 0 {
		t.Errorf("records = %v, want none: force skips the brake", got)
	}
}
