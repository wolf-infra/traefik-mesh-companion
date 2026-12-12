package monitor

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

func TestRouters(t *testing.T) {
	two := []core.Router{{Name: "web"}, {Name: "api"}}
	tests := []struct {
		name string
		svc  core.Service
		want []core.Router
	}{
		{"service without routers gets a default router", core.Service{}, []core.Router{{Name: "default"}}},
		{"service with hosts but no routers still gets a default router", core.Service{Hosts: []string{"a.zone"}}, []core.Router{{Name: "default"}}},
		{"empty (non-nil) router list gets a default router", core.Service{Routers: []core.Router{}}, []core.Router{{Name: "default"}}},
		{"one router is returned as is", core.Service{Routers: two[:1]}, two[:1]},
		{"routers keep their order", core.Service{Routers: two}, two},
	}
	for _, tc := range tests {
		if got := Routers(tc.svc); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Routers() = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestURL(t *testing.T) {
	web := core.Router{Name: "web", Hosts: []string{"app.example.com", "alt.example.com"}}
	withPath := core.Router{Name: "api", Hosts: []string{"app.example.com"}, Paths: []string{"/api", "/v2"}}
	withSlash := core.Router{Name: "root", Hosts: []string{"app.example.com"}, Paths: []string{"/"}}
	bare := core.Router{Name: "bare"}
	svc := core.Service{Hosts: []string{"svc.example.com"}}

	tests := []struct {
		name     string
		svc      core.Service
		router   core.Router
		override string
		want     string
	}{
		{"first router host", svc, web, "", "https://app.example.com"},
		{"first path is appended", svc, withPath, "", "https://app.example.com/api"},
		{"host-less router falls back to the service host", svc, bare, "", "https://svc.example.com"},
		{"nothing to monitor", core.Service{}, bare, "", ""},
		{"relative override is appended", svc, web, "/healthz", "https://app.example.com/healthz"},
		{"relative override is appended after the path", svc, withPath, "/healthz", "https://app.example.com/api/healthz"},
		{"no double slash with a root path", svc, withSlash, "/healthz", "https://app.example.com/healthz"},
		{"relative override on the service fallback", svc, bare, "/healthz", "https://svc.example.com/healthz"},
		{"relative override without any host", core.Service{}, bare, "/healthz", ""},
		{"absolute override replaces", svc, web, "http://internal:8080/status", "http://internal:8080/status"},
		{"absolute override works without hosts", core.Service{}, bare, "tcp://db:5432", "tcp://db:5432"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := URL(tc.svc, tc.router, tc.override); got != tc.want {
				t.Errorf("URL() = %q, want %q", got, tc.want)
			}
		})
	}
}
