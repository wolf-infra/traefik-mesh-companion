package cloudflare

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	provider "github.com/wolf-361/traefik-mesh-companion/internal/dns"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

func TestClientInitializationWithoutConfig(t *testing.T) {
	t.Setenv("CLOUDFLARE_API_TOKEN", "")
	t.Setenv("CLOUDFLARE_TARGET_DOMAIN", "")

	pipelineCfg := &config.Pipeline{}
	client := New(pipelineCfg, nil)

	if client != nil {
		t.Errorf("Expected New() to return nil when config is missing")
	}
}

func TestExtractMeshHosts_WithFilters(t *testing.T) {
	services := []core.Service{
		traefik.ServiceFromLabels("public-website", map[string]string{
			"traefik.http.routers.web.rule":        "Host(`www.public.com`)",
			"traefik.http.routers.web.mesh.public": "true", // Will match filter!
		}),
		traefik.ServiceFromLabels("internal-database", map[string]string{
			"traefik.http.routers.db.rule":        "Host(`db.internal.local`)",
			"traefik.http.routers.db.mesh.public": "false", // Will be dropped by filter!
		}),
		traefik.ServiceFromLabels("ignored-public-api", map[string]string{
			"traefik.http.routers.api.rule":         "Host(`api.public.com`)",
			"traefik.http.routers.api.mesh.public":  "true",  // Passes filter...
			"traefik.http.routers.api.mesh.managed": "false", // ...but explicitly ignored!
		}),
	}

	active, ignored := provider.SelectHosts(services, config.Pipeline{FilterLabel: "traefik.http.routers.*.mesh.public", FilterValue: "true"}, "external")

	expectedActive := map[string]bool{
		"www.public.com": true,
	}
	expectedIgnored := map[string]bool{
		"api.public.com": true,
	}

	if !reflect.DeepEqual(active, expectedActive) {
		t.Errorf("Active Hosts Failed.\nExpected: %v\nGot: %v", expectedActive, active)
	}
	if !reflect.DeepEqual(ignored, expectedIgnored) {
		t.Errorf("Ignored Hosts Failed.\nExpected: %v\nGot: %v", expectedIgnored, ignored)
	}
}
