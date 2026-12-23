package gatus

import (
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// Repro: Gatus has no cleanup flag; an empty discovery must not wipe every owned endpoint.
func TestProcessEmptyDiscoveryKeepsEndpoints(t *testing.T) {
	f, srv := newFakeBridge(t)
	c := newTestClient(srv, true, false)
	if err := c.Process([]core.Service{web, api}); err != nil {
		t.Fatal(err)
	}
	_ = c.Process(nil)
	if got := f.state(); len(got) != 2 {
		t.Errorf("after one empty discovery endpoints = %v, want both kept (mass deletion)", got)
	}
}

// Repro: an endpoint whose service is missing for a single cycle must not be deleted yet.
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
}
