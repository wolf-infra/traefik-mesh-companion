package cloudflare

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// A host with TMC's correct A record plus a manual AAAA listed first must be left alone.
// Note: the fake does not model Cloudflare's 81058 "identical record exists" error, so on the
// real API the PATCH below fails (every cycle, since a failed Sync is not cached) instead of
// silently replacing the AAAA as it does here.
func TestReproDualStackKeepsManualAAAA(t *testing.T) {
	f, srv := newFakeCloudflare(t, zoneExample)
	f.records["z1"] = []fakeRecord{
		{ID: "aaaa", Type: "AAAA", Name: "app.example.com", Content: "2001:db8::1", TTL: 1},
		{ID: "a", Type: "A", Name: "app.example.com", Content: "203.0.113.10", TTL: 1},
	}
	c := newTestClient(t, srv, "203.0.113.10", config.Pipeline{}, false)

	if err := c.Sync(hosts("app.example.com"), nil, "203.0.113.10", false); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if w := f.writeCalls(); len(w) != 0 {
		t.Errorf("writes = %v, want none (a correct A record already exists)", w)
	}
	want := []string{"z1/app.example.com=2001:db8::1(AAAA)", "z1/app.example.com=203.0.113.10(A)"}
	if got := f.state(); !reflect.DeepEqual(got, want) {
		t.Errorf("state = %v, want %v", got, want)
	}
}

// The periodic pass should repair a record deleted by hand even when the host set is unchanged.
func TestReproPeriodicSyncRepairsDeletedRecord(t *testing.T) {
	f, srv := newFakeCloudflare(t, zoneExample)
	c := newTestClient(t, srv, tunnel, config.Pipeline{}, false)
	public := svc("public", map[string]string{"traefik.http.routers.p.rule": "Host(`pub.example.com`)", "mesh.dns.external": "true"})

	if err := c.Process([]core.Service{public}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.records["z1"] = nil // deleted by hand in the dashboard
	f.mu.Unlock()

	if err := c.Process([]core.Service{public}); err != nil { // next SYNC_INTERVAL tick
		t.Fatal(err)
	}
	if got := f.state(); len(got) != 1 {
		t.Errorf("state = %v, want the deleted CNAME recreated", got)
	}
}
