//go:build contract

package cloudflare

// Contract tests for Cloudflare.
//
// Spec (no account): the published OpenAPI spec still offers what TMC calls.
// Live (only when CF_TEST_TOKEN and CF_TEST_ZONE are set, see issue #71): TMC's real client
// against a dedicated test zone, using only tmc-ci-* records.
//
//	go test -tags contract -run Contract ./internal/dns/cloudflare/

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/contracttest"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const specURL = "https://raw.githubusercontent.com/cloudflare/api-schemas/main/openapi.json"

func TestContractCloudflareSpec(t *testing.T) {
	spec := contracttest.Load(t, "Cloudflare", specURL)
	record := []string{"type", "name", "content", "proxied", "ttl", "comment"} // comment carries DNS_OWNER
	spec.RequireServer(t, apiURL)

	zones := spec.Operation(t, "GET", "/zones")
	zones.RequireParams(t, "page", "per_page")
	zones.RequireResponseFields(t, "200", "result", "result_info", "id", "name", "total_pages")

	list := spec.Operation(t, "GET", "/zones/{zone_id}/dns_records")
	list.RequireParams(t, "page", "per_page")
	list.RequireResponseFields(t, "200", append(record, "id", "result", "result_info")...)

	spec.Operation(t, "POST", "/zones/{zone_id}/dns_records").RequireRequestFields(t, record...)
	spec.Operation(t, "PATCH", "/zones/{zone_id}/dns_records/{dns_record_id}").RequireRequestFields(t, record...)
	spec.Operation(t, "DELETE", "/zones/{zone_id}/dns_records/{dns_record_id}")
}

func TestContractCloudflareLive(t *testing.T) {
	token, zone := os.Getenv("CF_TEST_TOKEN"), os.Getenv("CF_TEST_ZONE")
	if token == "" || zone == "" {
		t.Skip("CF_TEST_TOKEN / CF_TEST_ZONE not set (see issue #71)")
	}
	c := newClient(&Config{Token: token, Target: "example.com"}, &config.Pipeline{}, core.NewExecutor(false), "tmc-ci")
	c.guard.Force = true // the brake is unit-tested; deletions still wait one sync
	if err := c.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	zoneID := c.zoneMap[zone]
	if zoneID == "" {
		t.Fatalf("token does not see zone %s (sees %v)", zone, c.zoneMap)
	}
	ctx := context.Background()
	ours := func() []dnsRecord {
		recs, err := c.listRecords(ctx, zoneID)
		if err != nil {
			t.Fatalf("listing records: %v", err)
		}
		var out []dnsRecord
		for _, r := range recs {
			if strings.HasPrefix(r.Name, "tmc-ci-") {
				out = append(out, r)
			}
		}
		return out
	}
	records := func() map[string]string {
		out := map[string]string{}
		for _, r := range ours() {
			out[r.Name] = r.Type + " " + r.Content + " # " + r.Comment
		}
		return out
	}
	purge := func() { // best effort: a failed list or delete must not fail the run
		recs, _ := c.listRecords(ctx, zoneID)
		for _, r := range recs {
			if strings.HasPrefix(r.Name, "tmc-ci-") {
				_ = c.deleteRecord(ctx, zoneID, r.ID)
			}
		}
	}
	purge() // leftovers from a crashed run
	t.Cleanup(purge)

	host := "tmc-ci-" + time.Now().UTC().Format("20060102150405") + "." + zone
	steps := []struct {
		name    string
		target  string
		active  map[string]bool
		cleanup bool
		want    map[string]string
	}{
		{"create", "example.com", map[string]bool{host: true}, false, map[string]string{host: "CNAME example.com # managed-by: tmc-ci"}},
		{"update", "example.org", map[string]bool{host: true}, false, map[string]string{host: "CNAME example.org # managed-by: tmc-ci"}},
		{"no change", "example.org", map[string]bool{host: true}, false, map[string]string{host: "CNAME example.org # managed-by: tmc-ci"}},
		{"cleanup waits one sync", "example.org", nil, true, map[string]string{host: "CNAME example.org # managed-by: tmc-ci"}},
		{"cleanup", "example.org", nil, true, map[string]string{}},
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
