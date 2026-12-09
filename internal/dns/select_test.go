package provider

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

func set(hosts ...string) map[string]bool {
	m := make(map[string]bool)
	for _, h := range hosts {
		m[h] = true
	}
	return m
}

func TestSelectHosts(t *testing.T) {
	docker := []core.Service{
		traefik.ServiceFromLabels("public", map[string]string{
			"traefik.http.routers.pub.rule":        "Host(`pub.zone`)",
			"traefik.http.routers.pub.entrypoints": "https",
		}),
		traefik.ServiceFromLabels("private", map[string]string{
			"traefik.http.routers.priv.rule":        "Host(`priv.zone`)",
			"traefik.http.routers.priv.entrypoints": "internal",
		}),
		traefik.ServiceFromLabels("forced", map[string]string{
			"traefik.http.routers.f.rule":        "Host(`forced.zone`)",
			"traefik.http.routers.f.entrypoints": "internal",
			"mesh.dns.external":                  "true",
		}),
		traefik.ServiceFromLabels("blocked", map[string]string{
			"traefik.http.routers.b.rule":        "Host(`blocked.zone`)",
			"traefik.http.routers.b.entrypoints": "https",
			"mesh.routers.b.dns.external":        "false",
		}),
		traefik.ServiceFromLabels("legacy", map[string]string{
			"traefik.http.routers.l.rule":         "Host(`legacy.zone`)",
			"traefik.http.routers.l.entrypoints":  "https",
			"traefik.http.routers.l.mesh.managed": "false",
		}),
		traefik.ServiceFromLabels("router-managed", map[string]string{
			"traefik.http.routers.m.rule": "Host(`managed.zone`)",
			"mesh.routers.m.managed":      "false",
		}),
		traefik.ServiceFromLabels("custom", map[string]string{
			"traefik.http.routers.c.rule":        "Host(`custom.zone`)",
			"traefik.http.routers.c.mesh.public": "yes",
		}),
	}
	// A host-less router falls back to the service hosts.
	fallback := core.Service{Hosts: []string{"fallback.zone"}, Routers: []core.Router{{Name: "x", EntryPoints: []string{"https"}}}}
	services := append(docker, fallback)

	tests := []struct {
		name        string
		pipeline    config.Pipeline
		scope       string
		wantActive  map[string]bool
		wantIgnored map[string]bool
	}{
		{
			name:        "no filter selects everything",
			pipeline:    config.Pipeline{},
			scope:       "internal",
			wantActive:  set("pub.zone", "priv.zone", "forced.zone", "blocked.zone", "custom.zone", "fallback.zone"),
			wantIgnored: set("legacy.zone", "managed.zone"),
		},
		{
			name:        "entrypoints filter with overrides",
			pipeline:    config.Pipeline{FilterLabel: "traefik.http.routers.*.entrypoints", FilterValue: "https"},
			scope:       "external",
			wantActive:  set("pub.zone", "forced.zone", "fallback.zone"),
			wantIgnored: set("legacy.zone"),
		},
		{
			name:        "wildcard label filter",
			pipeline:    config.Pipeline{FilterLabel: "traefik.http.routers.*.mesh.public", FilterValue: "yes"},
			scope:       "internal",
			wantActive:  set("custom.zone"),
			wantIgnored: set(),
		},
		{
			name:        "plain label filter (kubernetes default)",
			pipeline:    config.Pipeline{FilterLabel: "mesh.dns.external", FilterValue: "true"},
			scope:       "external",
			wantActive:  set("forced.zone"),
			wantIgnored: set(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			active, ignored := SelectHosts(services, tt.pipeline, tt.scope)
			if !reflect.DeepEqual(active, tt.wantActive) {
				t.Errorf("active = %v, want %v", active, tt.wantActive)
			}
			if !reflect.DeepEqual(ignored, tt.wantIgnored) {
				t.Errorf("ignored = %v, want %v", ignored, tt.wantIgnored)
			}
		})
	}
}

func TestMatchFilter(t *testing.T) {
	if !matchFilter("web,websecure", " nope , websecure") {
		t.Error("expected match")
	}
	if matchFilter("web", " , ") {
		t.Error("empty filters must not match")
	}
}
