package traefik

import (
	"reflect"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

func TestServiceFromLabels(t *testing.T) {
	labels := map[string]string{
		"traefik.enable":                       "true",
		"traefik.http.routers.web.rule":        "Host(`app.zone`) && PathPrefix(`/ui`)",
		"traefik.http.routers.web.entrypoints": "internal, websecure",
		"traefik.http.routers.api.rule":        "Host(`api.zone`, `app.zone`)",
		"traefik.http.routers.bare.rule":       "PathPrefix(`/x`)",
		"traefik.http.routers.noroute.tls":     "true",
		"mesh.kuma.tags":                       "prod",
	}

	got := ServiceFromLabels("app", labels)

	want := core.Service{
		Name:   "app",
		Labels: labels,
		Hosts:  []string{"api.zone", "app.zone"},
		Routers: []core.Router{
			{Name: "api", Hosts: []string{"api.zone", "app.zone"}},
			{Name: "bare", Paths: []string{"/x"}},
			{Name: "web", Hosts: []string{"app.zone"}, Paths: []string{"/ui"}, EntryPoints: []string{"internal", "websecure"}},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ServiceFromLabels mismatch\n got: %+v\nwant: %+v", got, want)
	}
}

func TestServiceFromLabels_NoRouters(t *testing.T) {
	got := ServiceFromLabels("worker", map[string]string{"traefik.enable": "true"})
	if got.Routers != nil || got.Hosts != nil {
		t.Errorf("expected no routers/hosts, got %+v", got)
	}
}

func TestSplitList(t *testing.T) {
	if got := SplitList(" a, ,b "); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("SplitList = %v", got)
	}
	if got := SplitList(""); got != nil {
		t.Errorf("SplitList(\"\") = %v, want nil", got)
	}
}
