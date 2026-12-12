package core

import "testing"

func TestLookup(t *testing.T) {
	svc := Service{Labels: map[string]string{
		"mesh.routers.web.kuma.url":             "/router-kuma",
		"mesh.routers.web.url":                  "/router-plain",
		"traefik.http.routers.api.mesh.managed": "false",
		"mesh.routers.api.managed":              "true",
		"traefik.http.routers.old.mesh.managed": "false",
		"mesh.kuma.url":                         "/global-kuma",
		"mesh.url":                              "/global-plain",
		"mesh.managed":                          "global",
	}}

	tests := []struct {
		name   string
		router string
		keys   []string
		want   string
	}{
		{"router kuma key wins", "web", []string{"kuma.url", "url"}, "/router-kuma"},
		{"router plain beats global kuma", "web", []string{"nope", "url"}, "/router-plain"},
		{"mesh.routers beats legacy", "api", []string{"managed"}, "true"},
		{"legacy router key", "old", []string{"managed"}, "false"},
		{"falls back to global, keys in order", "other", []string{"kuma.url", "url"}, "/global-kuma"},
		{"global plain", "other", []string{"url"}, "/global-plain"},
		{"empty router skips router scope", "", []string{"managed"}, "global"},
		{"missing", "web", []string{"absent"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := svc.Lookup(tt.router, tt.keys...); got != tt.want {
				t.Errorf("Lookup(%q, %v) = %q, want %q", tt.router, tt.keys, got, tt.want)
			}
		})
	}
}

func TestLookupEdgeCases(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
		router string
		keys   []string
		want   string
	}{
		{"nil labels", nil, "web", []string{"url"}, ""},
		{"no keys", map[string]string{"mesh.url": "/x"}, "web", nil, ""},
		{"an empty value still wins over a lower scope", map[string]string{"mesh.routers.web.url": "", "mesh.url": "/x"}, "web", []string{"url"}, ""},
		{"another router's label is ignored", map[string]string{"mesh.routers.api.url": "/api"}, "web", []string{"url"}, ""},
		{"router scope beats an earlier key at service scope", map[string]string{"mesh.kuma.url": "/svc", "mesh.routers.web.url": "/router"}, "web", []string{"kuma.url", "url"}, "/router"},
		{"router names with dots", map[string]string{"mesh.routers.ns-app.v2.url": "/v2"}, "ns-app.v2", []string{"url"}, "/v2"},
		{"keys are case-sensitive", map[string]string{"mesh.URL": "/x"}, "", []string{"url"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Service{Labels: tt.labels}).Lookup(tt.router, tt.keys...); got != tt.want {
				t.Errorf("Lookup() = %q, want %q", got, tt.want)
			}
		})
	}
}
