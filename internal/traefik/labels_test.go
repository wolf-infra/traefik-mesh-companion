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

func TestServiceFromLabelsEdgeCases(t *testing.T) {
	tests := []struct {
		name        string
		labels      map[string]string
		wantRouters []core.Router
		wantHosts   []string
	}{
		{"nil labels", nil, nil, nil},
		{"tcp and udp routers are ignored", map[string]string{
			"traefik.tcp.routers.db.rule":  "HostSNI(`db.zone`)",
			"traefik.udp.routers.dns.rule": "x",
		}, nil, nil},
		{"entrypoints without a rule make no router", map[string]string{
			"traefik.http.routers.web.entrypoints": "websecure",
		}, nil, nil},
		{"an empty rule still makes a router without hosts", map[string]string{
			"traefik.http.routers.web.rule": "",
		}, []core.Router{{Name: "web"}}, nil},
		{"router names may contain dots and dashes", map[string]string{
			"traefik.http.routers.my.app-v2.rule": "Host(`v2.zone`)",
		}, []core.Router{{Name: "my.app-v2", Hosts: []string{"v2.zone"}}}, []string{"v2.zone"}},
		{"service hosts are deduplicated in router order", map[string]string{
			"traefik.http.routers.b.rule": "Host(`shared.zone`, `b.zone`)",
			"traefik.http.routers.a.rule": "Host(`a.zone`, `shared.zone`)",
		}, []core.Router{
			{Name: "a", Hosts: []string{"a.zone", "shared.zone"}},
			{Name: "b", Hosts: []string{"shared.zone", "b.zone"}},
		}, []string{"a.zone", "shared.zone", "b.zone"}},
		{"a negated host is not a service host", map[string]string{
			"traefik.http.routers.web.rule": "Host(`app.zone`) && !Host(`admin.zone`)",
		}, []core.Router{{Name: "web", Hosts: []string{"app.zone"}}}, []string{"app.zone"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ServiceFromLabels("svc", tc.labels)
			if got.Name != "svc" || !reflect.DeepEqual(got.Routers, tc.wantRouters) || !reflect.DeepEqual(got.Hosts, tc.wantHosts) {
				t.Errorf("got routers %+v hosts %v, want routers %+v hosts %v", got.Routers, got.Hosts, tc.wantRouters, tc.wantHosts)
			}
		})
	}
}

func TestSplitListTable(t *testing.T) {
	tests := []struct {
		raw  string
		want []string
	}{
		{"web", []string{"web"}},
		{"web,websecure", []string{"web", "websecure"}},
		{" web , websecure ", []string{"web", "websecure"}},
		{",,web,,", []string{"web"}},
		{" , ", nil},
		{"web,web", []string{"web", "web"}},
	}
	for _, tc := range tests {
		if got := SplitList(tc.raw); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SplitList(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
