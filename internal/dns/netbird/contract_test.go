//go:build contract

package netbird

// Contract tests for NetBird.
//
// Spec (no account): the published OpenAPI spec still offers what TMC calls.
// Live (only when NETBIRD_TEST_TOKEN and NETBIRD_TEST_ZONE are set, see issue #71): TMC's real
// client against a dedicated NetBird account, using only tmc-ci-* records.
//
//	go test -tags contract -run Contract ./internal/dns/netbird/

import (
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/contracttest"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const specURL = "https://raw.githubusercontent.com/netbirdio/netbird/main/shared/management/http/api/openapi.yml"

func TestContractNetBirdSpec(t *testing.T) {
	spec := contracttest.Load(t, "NetBird", specURL)
	record := []string{"name", "type", "content", "ttl"}

	spec.Operation(t, "GET", "/api/dns/zones").RequireResponseFields(t, "200", "id", "name")
	spec.Operation(t, "GET", "/api/dns/zones/{zoneId}/records").RequireResponseFields(t, "200", append(record, "id")...)
	create := spec.Operation(t, "POST", "/api/dns/zones/{zoneId}/records")
	create.RequireRequestFields(t, record...)
	create.RequireResponseFields(t, "200", "id") // TMC remembers the records it created by ID
	spec.Operation(t, "PUT", "/api/dns/zones/{zoneId}/records/{recordId}").RequireRequestFields(t, record...)
	spec.Operation(t, "DELETE", "/api/dns/zones/{zoneId}/records/{recordId}")
}

func TestContractNetBirdLive(t *testing.T) {
	token, zone := os.Getenv("NETBIRD_TEST_TOKEN"), os.Getenv("NETBIRD_TEST_ZONE")
	if token == "" || zone == "" {
		t.Skip("NETBIRD_TEST_TOKEN / NETBIRD_TEST_ZONE not set (see issue #71)")
	}
	apiURL := os.Getenv("NETBIRD_TEST_API_URL")
	if apiURL == "" {
		apiURL = "https://api.netbird.io/api"
	}
	c := &Client{
		nbCfg:       &Config{Token: token, APIURL: apiURL, Target: "100.64.0.10"},
		pipelineCfg: &config.Pipeline{},
		exec:        core.NewExecutor(false),
		httpClient:  &http.Client{Timeout: 30 * time.Second},
		zoneMap:     map[string]string{},
		owned:       map[string]bool{},
		now:         time.Now,
		guard:       core.DeleteGuard{Force: true}, // the brake is unit-tested; deletions still wait one sync
	}
	if err := c.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	zoneID := c.zoneMap[zone]
	if zoneID == "" {
		t.Fatalf("zone %s not found (have %v)", zone, c.zoneMap)
	}
	list := func() []Record {
		var recs []Record
		if err := c.call(http.MethodGet, "/dns/zones/"+zoneID+"/records", nil, &recs); err != nil {
			t.Fatalf("listing records: %v", err)
		}
		return recs
	}
	records := func() map[string]string {
		out := map[string]string{}
		for _, r := range list() {
			if strings.HasPrefix(r.Name, "tmc-ci-") {
				out[r.Name] = r.Type + " " + r.Content
			}
		}
		return out
	}
	purge := func() {
		for _, r := range list() {
			if strings.HasPrefix(r.Name, "tmc-ci-") {
				_ = c.call(http.MethodDelete, "/dns/zones/"+zoneID+"/records/"+r.ID, nil, nil)
			}
		}
	}
	purge()
	t.Cleanup(purge)

	host := "tmc-ci-" + time.Now().UTC().Format("20060102150405") + "." + zone
	steps := []struct {
		name    string
		target  string
		active  map[string]bool
		cleanup bool
		want    map[string]string
	}{
		{"create", "100.64.0.10", map[string]bool{host: true}, false, map[string]string{host: "A 100.64.0.10"}},
		{"update", "100.64.0.11", map[string]bool{host: true}, false, map[string]string{host: "A 100.64.0.11"}},
		{"no change", "100.64.0.11", map[string]bool{host: true}, false, map[string]string{host: "A 100.64.0.11"}},
		{"cleanup waits one sync", "100.64.0.11", nil, true, map[string]string{host: "A 100.64.0.11"}},
		{"cleanup", "100.64.0.11", nil, true, map[string]string{}},
	}
	for _, s := range steps {
		if err := c.Sync(s.active, nil, s.target, s.cleanup); err != nil {
			t.Fatalf("%s: Sync: %v", s.name, err)
		}
		if got := records(); !reflect.DeepEqual(got, s.want) {
			t.Errorf("%s: records = %v, want %v", s.name, got, s.want)
		}
	}
}
