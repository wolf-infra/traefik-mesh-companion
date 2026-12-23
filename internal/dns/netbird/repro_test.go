package netbird

import (
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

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
