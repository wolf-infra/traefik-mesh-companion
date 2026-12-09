package netbird

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	provider "github.com/wolf-361/traefik-mesh-companion/internal/dns"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

func TestClientInitializationWithoutConfig(t *testing.T) {
	t.Setenv("NETBIRD_API_TOKEN", "")
	t.Setenv("NETBIRD_TARGET_IP", "")

	pipelineCfg := &config.Pipeline{}
	client := New(pipelineCfg, nil)

	if client != nil {
		t.Errorf("Expected New() to return nil when config is missing")
	}
}

func TestProcessLogic_ASTParsing(t *testing.T) {
	// Simulate services hitting the pure extractor
	services := []core.Service{
		traefik.ServiceFromLabels("app-1", map[string]string{
			// Standard active router
			"traefik.http.routers.web.rule": "Host(`app.internal.zone`)",
		}),
		traefik.ServiceFromLabels("app-2", map[string]string{
			// Explicitly ignored router
			"traefik.http.routers.api.rule":         "Host(`api.internal.zone`)",
			"traefik.http.routers.api.mesh.managed": "false",
		}),
		traefik.ServiceFromLabels("app-3", map[string]string{
			// Complex AST rule with multiple hosts
			"traefik.http.routers.admin.rule": "Host(`admin1.zone`, `admin2.zone`) && PathPrefix(`/`)",
		}),
	}

	// Test the pure extraction logic (No HTTP calls!)
	active, ignored := provider.SelectHosts(services, config.Pipeline{}, "internal")

	expectedActive := map[string]bool{
		"app.internal.zone": true,
		"admin1.zone":       true,
		"admin2.zone":       true,
	}

	expectedIgnored := map[string]bool{
		"api.internal.zone": true,
	}

	if !reflect.DeepEqual(active, expectedActive) {
		t.Errorf("AST Parsing Active Hosts Failed.\nExpected: %v\nGot: %v", expectedActive, active)
	}

	if !reflect.DeepEqual(ignored, expectedIgnored) {
		t.Errorf("AST Parsing Ignored Hosts Failed.\nExpected: %v\nGot: %v", expectedIgnored, ignored)
	}
}
