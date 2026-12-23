package netbird

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// A host with TMC's correct A record plus a manual AAAA listed first must be left alone.
func TestReproDualStackKeepsManualAAAA(t *testing.T) {
	f, srv := newFakeNetBird(t, zoneExample)
	f.records["z1"] = []Record{
		{ID: "aaaa", Type: "AAAA", Name: "app.example.com", Content: "fd00::1", TTL: 300},
		{ID: "a", Type: "A", Name: "app.example.com", Content: "10.0.0.1", TTL: 300},
	}
	c := newTestClient(t, srv, config.Pipeline{}, false)

	if err := c.Sync(hosts("app.example.com"), nil, "10.0.0.1", false); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if w := f.writeCalls(); len(w) != 0 {
		t.Errorf("writes = %v, want none (a correct A record already exists)", w)
	}
	want := []string{"z1/app.example.com=10.0.0.1(A)", "z1/app.example.com=fd00::1(AAAA)"}
	if got := f.state(); !reflect.DeepEqual(got, want) {
		t.Errorf("state = %v, want %v", got, want)
	}
}

// The periodic pass should repair a record deleted by hand even when the host set is unchanged.
func TestReproPeriodicSyncRepairsDeletedRecord(t *testing.T) {
	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{}, false)
	web := svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)"})

	if err := c.Process([]core.Service{web}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.records["z1"] = nil // deleted by hand in the dashboard
	f.mu.Unlock()

	if err := c.Process([]core.Service{web}); err != nil { // next SYNC_INTERVAL tick
		t.Fatal(err)
	}
	if got := f.state(); len(got) != 1 {
		t.Errorf("state = %v, want the deleted A record recreated", got)
	}
}
