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
	services := []core.Service{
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
	services = append(services, core.Service{Hosts: []string{"fallback.zone"}, Routers: []core.Router{{Name: "x", EntryPoints: []string{"https"}}}})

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

func TestSelectHostsEdgeCases(t *testing.T) {
	r := func(name string, hosts ...string) core.Router { return core.Router{Name: name, Hosts: hosts} }

	tests := []struct {
		name        string
		services    []core.Service
		pipeline    config.Pipeline
		wantActive  map[string]bool
		wantIgnored map[string]bool
	}{
		{
			name:        "no services",
			wantActive:  set(),
			wantIgnored: set(),
		},
		{
			name:        "service without routers",
			services:    []core.Service{{Name: "bare", Hosts: []string{"bare.zone"}}},
			wantActive:  set(),
			wantIgnored: set(),
		},
		{
			name:        "router and service without hosts",
			services:    []core.Service{{Name: "empty", Routers: []core.Router{r("x")}}},
			wantActive:  set(),
			wantIgnored: set(),
		},
		{
			name:        "hosts are lowercased, trimmed of the root dot and deduplicated",
			services:    []core.Service{{Routers: []core.Router{r("a", "App.Example.COM", "app.example.com.", "app.example.com")}}},
			wantActive:  set("app.example.com"),
			wantIgnored: set(),
		},
		{
			name:        "a bare root dot is dropped",
			services:    []core.Service{{Routers: []core.Router{r("a", ".", "ok.zone")}}},
			wantActive:  set("ok.zone"),
			wantIgnored: set(),
		},
		{
			name: "a host shared by a managed and an unmanaged router is in both sets",
			services: []core.Service{{
				Labels:  map[string]string{"mesh.routers.b.managed": "false"},
				Routers: []core.Router{r("a", "shared.zone"), r("b", "shared.zone")},
			}},
			wantActive:  set("shared.zone"),
			wantIgnored: set("shared.zone"),
		},
		{
			name: "override and managed values are case-insensitive",
			services: []core.Service{
				{Labels: map[string]string{"mesh.dns.internal": "TRUE"}, Routers: []core.Router{r("a", "forced.zone")}},
				{Labels: map[string]string{"mesh.dns.internal": "False"}, Routers: []core.Router{r("b", "blocked.zone")}},
				{Labels: map[string]string{"mesh.managed": "FALSE"}, Routers: []core.Router{r("c", "unmanaged.zone")}},
			},
			pipeline:    config.Pipeline{FilterLabel: "mesh.never", FilterValue: "x"},
			wantActive:  set("forced.zone"),
			wantIgnored: set(),
		},
		{
			name: "an unrecognised override falls through to the filter",
			services: []core.Service{
				{Labels: map[string]string{"mesh.dns.internal": "yes", "scope": "lan"}, Routers: []core.Router{r("a", "a.zone")}},
				{Labels: map[string]string{"mesh.dns.internal": "yes"}, Routers: []core.Router{r("b", "b.zone")}},
			},
			pipeline:    config.Pipeline{FilterLabel: "scope", FilterValue: "lan"},
			wantActive:  set("a.zone"),
			wantIgnored: set(),
		},
		{
			name:        "a filter label without a value selects everything",
			services:    []core.Service{{Routers: []core.Router{r("a", "a.zone")}}},
			pipeline:    config.Pipeline{FilterLabel: "scope"},
			wantActive:  set("a.zone"),
			wantIgnored: set(),
		},
		{
			name: "a filter value matches any of several entrypoints",
			services: []core.Service{
				{Routers: []core.Router{{Name: "a", Hosts: []string{"a.zone"}, EntryPoints: []string{"web", "websecure"}}}},
				{Routers: []core.Router{{Name: "b", Hosts: []string{"b.zone"}, EntryPoints: []string{"internal"}}}},
				{Routers: []core.Router{{Name: "c", Hosts: []string{"c.zone"}}}},
			},
			pipeline:    config.Pipeline{FilterLabel: "traefik.http.routers.*.entrypoints", FilterValue: "https, websecure"},
			wantActive:  set("a.zone"),
			wantIgnored: set(),
		},
		{
			name: "an entrypoint filter matches whole names only",
			services: []core.Service{
				{Routers: []core.Router{{Name: "a", Hosts: []string{"a.zone"}, EntryPoints: []string{"https"}}}},
				{Routers: []core.Router{{Name: "b", Hosts: []string{"b.zone"}, EntryPoints: []string{"https-lan"}}}},
			},
			pipeline:    config.Pipeline{FilterLabel: "traefik.http.routers.*.entrypoints", FilterValue: "https"},
			wantActive:  set("a.zone"),
			wantIgnored: set(),
		},
		{
			name: "unmanaged hosts filtered out of the pipeline are not protected",
			services: []core.Service{
				{Labels: map[string]string{"mesh.managed": "false"}, Routers: []core.Router{r("a", "a.zone")}},
			},
			pipeline:    config.Pipeline{FilterLabel: "scope", FilterValue: "lan"},
			wantActive:  set(),
			wantIgnored: set(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			active, ignored := SelectHosts(tt.services, tt.pipeline, "internal")
			if !reflect.DeepEqual(active, tt.wantActive) {
				t.Errorf("active = %v, want %v", active, tt.wantActive)
			}
			if !reflect.DeepEqual(ignored, tt.wantIgnored) {
				t.Errorf("ignored = %v, want %v", ignored, tt.wantIgnored)
			}
		})
	}
}

func TestFilterValue(t *testing.T) {
	svc := core.Service{Labels: map[string]string{
		"scope":                           "lan",
		"traefik.http.routers.web.public": "yes",
		"traefik.http.routers.api.public": "no",
	}}
	web := core.Router{Name: "web", EntryPoints: []string{"websecure", "web"}}
	tests := []struct {
		label  string
		router core.Router
		want   string
	}{
		{"traefik.http.routers.*.entrypoints", web, "websecure,web"},
		{"traefik.http.routers.*.entrypoints", core.Router{Name: "none"}, ""},
		{"traefik.http.routers.*.public", web, "yes"},
		{"traefik.http.routers.*.public", core.Router{Name: "api"}, "no"},
		{"traefik.http.routers.*.public", core.Router{Name: "missing"}, ""},
		{"scope", web, "lan"},
		{"absent", web, ""},
	}
	for _, tc := range tests {
		if got := filterValue(svc, tc.router, tc.label); got != tc.want {
			t.Errorf("filterValue(%q, %q) = %q, want %q", tc.label, tc.router.Name, got, tc.want)
		}
	}
}

func TestMatchFilter(t *testing.T) {
	tests := []struct {
		value, filters string
		want           bool
	}{
		{"websecure", "websecure", true},
		{"web,websecure", " nope , websecure", true},
		{"websecure", "secure", false}, // exact match only
		{"https-lan", "https", false},
		{"web,https-lan", "https", false},
		{"web, https", "https", true}, // label values are trimmed too
		{"mesh,lan", "lan,wan", true},
		{"web", "websecure", false},
		{"web", " , ", false},
		{"web", "", false},
		{"", "web", false},
		{"", "", false},
		{"https", "HTTPS", false}, // filters are case-sensitive
	}
	for _, tc := range tests {
		if got := matchFilter(tc.value, tc.filters); got != tc.want {
			t.Errorf("matchFilter(%q, %q) = %v, want %v", tc.value, tc.filters, got, tc.want)
		}
	}
}
