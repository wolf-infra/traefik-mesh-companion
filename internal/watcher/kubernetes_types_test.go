package watcher

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

func loadFixture(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func TestIngressTranslation(t *testing.T) {
	var list ingressList
	loadFixture(t, "testdata/ingresses.json", &list)

	want := []core.Service{
		{
			Name:   "default/whoami",
			Hosts:  []string{"whoami.example.com", "who.example.com"},
			Labels: map[string]string{"mesh.dns.external": "true", "mesh.kuma.url": "/health"},
			Routers: []core.Router{{
				Name:        "default-whoami",
				Hosts:       []string{"whoami.example.com", "who.example.com"},
				EntryPoints: []string{"websecure"},
			}},
		},
		{
			// Dotted name → dash; wildcard host skipped.
			Name:    "media/my.app",
			Hosts:   []string{"jelly.example.com"},
			Labels:  map[string]string{},
			Routers: []core.Router{{Name: "media-my-app", Hosts: []string{"jelly.example.com"}}},
		},
		// default-backend (no rules) and wild (wildcard only) are dropped.
	}

	if got := list.services(); !reflect.DeepEqual(got, want) {
		t.Errorf("ingress translation mismatch\n got: %+v\nwant: %+v", got, want)
	}
}

func TestIngressRouteTranslation(t *testing.T) {
	var list ingressRouteList
	loadFixture(t, "testdata/ingressroutes.json", &list)

	want := []core.Service{
		{
			Name:   "adguard/adguard",
			Hosts:  []string{"dns.example.com"},
			Labels: map[string]string{"mesh.kuma.enable": "true"},
			Routers: []core.Router{{
				Name:        "adguard-adguard",
				Hosts:       []string{"dns.example.com"},
				Paths:       []string{"/admin"},
				EntryPoints: []string{"websecure"},
			}},
		},
		{
			Name:   "apps/multi",
			Hosts:  []string{"a.example.com", "b.example.com", "c.example.com"},
			Labels: map[string]string{},
			Routers: []core.Router{
				{Name: "apps-multi-0", Hosts: []string{"a.example.com", "b.example.com"}, EntryPoints: []string{"websecure", "internal"}},
				// route 1 has no host and is dropped; indexes stay stable.
				{Name: "apps-multi-2", Hosts: []string{"c.example.com"}, EntryPoints: []string{"websecure", "internal"}},
			},
		},
	}

	if got := list.services(); !reflect.DeepEqual(got, want) {
		t.Errorf("ingressroute translation mismatch\n got: %+v\nwant: %+v", got, want)
	}
}
