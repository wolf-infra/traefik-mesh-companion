package gatus

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// Reproductions of audit findings. They assert the correct behaviour and fail on current code.

// Claim 1a: an endpoint added to the bridge by hand (or by another tool) must survive a cycle.
func TestReproForeignEndpointSurvives(t *testing.T) {
	manual := GatusEndpoint{Name: "router", Group: "Network", URL: "https://192.168.1.1"}
	f, srv := newFakeBridge(t, manual)
	c := newTestClient(srv, true, false)
	if err := c.SyncState(); err != nil {
		t.Fatal(err)
	}
	if err := c.Process([]core.Service{web}); err != nil {
		t.Fatal(err)
	}
	want := []string{"Infrastructure/web-web -> https://web.example.com", "Network/router -> https://192.168.1.1"}
	if got := f.state(); !reflect.DeepEqual(got, want) {
		t.Errorf("endpoints = %v, want %v", got, want)
	}
}

// Claim 1b: two TMC instances (different Docker hosts) sharing one bridge must not remove each
// other's endpoints.
func TestReproTwoInstancesShareBridge(t *testing.T) {
	f, srv := newFakeBridge(t)
	a := newTestClient(srv, true, false)
	b := newTestClient(srv, true, false)

	if err := a.SyncState(); err != nil {
		t.Fatal(err)
	}
	if err := a.Process([]core.Service{web}); err != nil {
		t.Fatal(err)
	}
	if err := b.SyncState(); err != nil { // B boots after A created web-web
		t.Fatal(err)
	}
	for cycle := 1; cycle <= 3; cycle++ {
		_ = a.Process([]core.Service{web})
		_ = b.Process([]core.Service{api})
		want := []string{"Infrastructure/api-api -> https://api.example.com", "Infrastructure/web-web -> https://web.example.com"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("cycle %d: endpoints = %v, want %v (calls %v)", cycle, got, want, f.takeCalls())
		}
	}
}

// Claim 2: when the boot SyncState fails (bridge down), later cycles must still converge the
// bridge: a changed endpoint gets the new config and a removed service's endpoint is deleted.
// Relies on the fake's POST-never-overwrites (200 "exists") behaviour, which matches
// gatus-api-bridge internal/api/endpoint_add.go + internal/gatus/manager.go AddEndpoint.
func TestReproFailedBootSyncConverges(t *testing.T) {
	stale := GatusEndpoint{Name: "web-web", Group: "Infrastructure", URL: "https://old.example.com",
		Method: "GET", Interval: "60s", Conditions: []string{"[STATUS] == 200", "[RESPONSE_TIME] < 500"}}
	gone := GatusEndpoint{Name: "removed-removed", Group: "Infrastructure", URL: "https://removed.example.com"}
	f, srv := newFakeBridge(t, stale, gone)
	c := newTestClient(srv, true, false)

	f.fail[http.MethodGet] = http.StatusServiceUnavailable
	if err := c.SyncState(); err == nil {
		t.Fatal("SyncState should fail while the bridge is down")
	}
	delete(f.fail, http.MethodGet) // bridge comes back

	for cycle := 1; cycle <= 2; cycle++ {
		if err := c.Process([]core.Service{web}); err != nil {
			t.Fatal(err)
		}
		want := []string{"Infrastructure/web-web -> https://web.example.com"}
		if got := f.state(); !reflect.DeepEqual(got, want) {
			t.Errorf("cycle %d: endpoints = %v, want %v", cycle, got, want)
		}
	}
}
