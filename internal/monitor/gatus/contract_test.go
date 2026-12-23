//go:build contract

package gatus

// Contract test against a real gatus-api-bridge (the CI job starts its container).
//
//	CONTRACT_GATUS_BRIDGE_URL=http://127.0.0.1:8090 CONTRACT_GATUS_API_KEY=tmc-ci \
//	  go test -tags contract -run Contract ./internal/monitor/gatus/

import (
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

func contractClient(t *testing.T) *Client {
	t.Helper()
	url := os.Getenv("CONTRACT_GATUS_BRIDGE_URL")
	if url == "" {
		t.Skip("CONTRACT_GATUS_BRIDGE_URL not set")
	}
	return &Client{
		cfg:     &Config{BridgeURL: url, APIKey: os.Getenv("CONTRACT_GATUS_API_KEY"), AutoEnable: true, Owner: "tmc-ci", Cleanup: true},
		exec:    core.NewExecutor(false),
		http:    &http.Client{Timeout: 10 * time.Second},
		tracked: map[endpointKey]GatusEndpoint{},
	}
}

// remote lists what the bridge stores, as "group/name -> url".
func remote(t *testing.T, c *Client) map[string]string {
	t.Helper()
	fresh := &Client{cfg: c.cfg, exec: c.exec, http: c.http, tracked: map[endpointKey]GatusEndpoint{}}
	if err := fresh.SyncState(); err != nil {
		t.Fatalf("SyncState: %v", err)
	}
	out := map[string]string{}
	for k, ep := range fresh.tracked {
		out[k.group+"/"+k.name] = ep.URL
	}
	return out
}

func TestContractGatusBridge(t *testing.T) {
	c := contractClient(t)
	run := time.Now().UTC().Format("150405")
	group := "tmc-ci/" + run // a slash in the group must round-trip
	app := svc("app", map[string]string{
		"traefik.http.routers.web.rule": "Host(`app-" + run + ".example.com`)",
		"mesh.gatus.group":              group,
		"mesh.gatus.headers":            "X-Probe: 1",
		"mesh.gatus.conditions":         "[STATUS] == 200",
	})
	key := group + "/app-web"

	if err := c.SyncState(); err != nil {
		t.Fatalf("SyncState: %v", err)
	}

	t.Run("create", func(t *testing.T) {
		if err := c.Process([]core.Service{app}); err != nil {
			t.Fatal(err)
		}
		if got := remote(t, c)[key]; got != "https://app-"+run+".example.com" {
			t.Errorf("bridge has %q for %s", got, key)
		}
	})

	t.Run("the bridge returns the fields TMC compares", func(t *testing.T) {
		fresh := &Client{cfg: c.cfg, exec: c.exec, http: c.http, tracked: map[endpointKey]GatusEndpoint{}}
		if err := fresh.SyncState(); err != nil {
			t.Fatal(err)
		}
		stored := fresh.tracked[endpointKey{group, "app-web"}]
		want := c.owned(c.buildPayload(app, app.Routers[0]))
		if !sameEndpoint(stored, want) {
			t.Errorf("round trip changed the endpoint:\n stored %+v\n sent   %+v", stored, want)
		}
	})

	t.Run("a restarted client changes nothing", func(t *testing.T) {
		fresh := &Client{cfg: c.cfg, exec: c.exec, http: c.http, tracked: map[endpointKey]GatusEndpoint{}}
		if err := fresh.SyncState(); err != nil {
			t.Fatal(err)
		}
		before := remote(t, c)
		if err := fresh.Process([]core.Service{app}); err != nil {
			t.Fatal(err)
		}
		if after := remote(t, c); !reflect.DeepEqual(before, after) {
			t.Errorf("endpoints changed: %v -> %v", before, after)
		}
	})

	t.Run("a changed label replaces the endpoint", func(t *testing.T) {
		moved := app
		moved.Labels = map[string]string{"mesh.gatus.group": group, "mesh.gatus.url": "/healthz"}
		if err := c.Process([]core.Service{moved}); err != nil {
			t.Fatal(err)
		}
		if got := remote(t, c)[key]; got != "https://app-"+run+".example.com/healthz" {
			t.Errorf("bridge has %q after the change", got)
		}
	})

	t.Run("a removed service is deleted", func(t *testing.T) {
		c.guard.Force = true // the brake is unit-tested; the deletion still waits one sync
		if err := c.Process(nil); err != nil {
			t.Fatal(err)
		}
		if _, ok := remote(t, c)[key]; !ok {
			t.Fatalf("%s deleted on its first missing sync", key)
		}
		if err := c.Process(nil); err != nil {
			t.Fatal(err)
		}
		if _, ok := remote(t, c)[key]; ok {
			t.Errorf("%s still on the bridge", key)
		}
	})

	t.Run("a wrong API key is rejected", func(t *testing.T) {
		if c.cfg.APIKey == "" {
			t.Skip("bridge runs without an API key")
		}
		bad := &Client{cfg: &Config{BridgeURL: c.cfg.BridgeURL, APIKey: "wrong"}, exec: c.exec, http: c.http, tracked: map[endpointKey]GatusEndpoint{}}
		if err := bad.SyncState(); err == nil {
			t.Error("SyncState with a wrong key = nil, want error")
		}
	})
}
