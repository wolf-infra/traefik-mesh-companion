package netbird

import (
	"fmt"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// manyServices returns n services web0..web(n-1).example.com.
func manyServices(n int) []core.Service {
	var out []core.Service
	for i := range n {
		name := fmt.Sprintf("web%d", i)
		out = append(out, svc(name, map[string]string{"traefik.http.routers." + name + ".rule": "Host(`" + name + ".example.com`)"}))
	}
	return out
}

// Repro: an empty discovery (filter typo, wrong socket, CRD 404) must not wipe every owned record.
func TestProcessEmptyDiscoveryKeepsRecords(t *testing.T) {
	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{Cleanup: true}, false)
	if err := c.Process(manyServices(3)); err != nil {
		t.Fatal(err)
	}
	_ = c.Process(nil)
	if got := len(f.state()); got != 3 {
		t.Errorf("after one empty discovery %d of 3 records remain, want 3 (mass deletion)", got)
	}
}

// Repro: 20 of 25 hosts vanishing in one cycle must not be deleted immediately.
func TestProcessLargeDropIsNotDeletedAtOnce(t *testing.T) {
	f, srv := newFakeNetBird(t, zoneExample)
	c := newTestClient(t, srv, config.Pipeline{Cleanup: true}, false)
	if err := c.Process(manyServices(25)); err != nil {
		t.Fatal(err)
	}
	_ = c.Process(manyServices(5))
	if got := len(f.state()); got != 25 {
		t.Errorf("after 20 of 25 hosts vanished in one cycle %d records remain, want 25", got)
	}
}

// Repro: a host missing for a single cycle (container recreated) must not be deleted yet.
func TestProcessHostMissingOneCycleIsKept(t *testing.T) {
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
}
