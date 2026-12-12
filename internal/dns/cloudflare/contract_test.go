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

	"github.com/cloudflare/cloudflare-go/v6"
	"github.com/cloudflare/cloudflare-go/v6/dns"
	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/contracttest"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const specURL = "https://raw.githubusercontent.com/cloudflare/api-schemas/main/openapi.json"

func TestContractCloudflareSpec(t *testing.T) {
	spec := contracttest.Load(t, specURL)
	record := []string{"type", "name", "content", "proxied", "ttl"}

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
	c := &Client{
		cfCfg:       &Config{Token: token, Target: "example.com"},
		pipelineCfg: &config.Pipeline{},
		exec:        core.NewExecutor(false),
		zoneMap:     map[string]string{},
	}
	if err := c.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	zoneID := c.zoneMap[zone]
	if zoneID == "" {
		t.Fatalf("token does not see zone %s (sees %v)", zone, c.zoneMap)
	}
	ctx := context.Background()
	ours := func() []dns.RecordResponse {
		var out []dns.RecordResponse
		iter := c.api.DNS.Records.ListAutoPaging(ctx, dns.RecordListParams{ZoneID: cloudflare.F(zoneID)})
		for iter.Next() {
			if r := iter.Current(); strings.HasPrefix(r.Name, "tmc-ci-") {
				out = append(out, r)
			}
		}
		if err := iter.Err(); err != nil {
			t.Fatalf("listing records: %v", err)
		}
		return out
	}
	records := func() map[string]string {
		out := map[string]string{}
		for _, r := range ours() {
			out[r.Name] = string(r.Type) + " " + r.Content
		}
		return out
	}
	purge := func() {
		for _, r := range ours() {
			_, _ = c.api.DNS.Records.Delete(ctx, r.ID, dns.RecordDeleteParams{ZoneID: cloudflare.F(zoneID)})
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
		{"create", "example.com", map[string]bool{host: true}, false, map[string]string{host: "CNAME example.com"}},
		{"update", "example.org", map[string]bool{host: true}, false, map[string]string{host: "CNAME example.org"}},
		{"no change", "example.org", map[string]bool{host: true}, false, map[string]string{host: "CNAME example.org"}},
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
