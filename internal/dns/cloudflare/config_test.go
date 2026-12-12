package cloudflare

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		target  string
		wantNil bool
	}{
		{name: "nothing set", wantNil: true},
		{name: "token without target", token: "cf-token", wantNil: true},
		{name: "target without token", target: "tunnel.example.net", wantNil: true},
		{name: "hostname target", token: "cf-token", target: "tunnel.example.net"},
		{name: "IP target", token: "cf-token", target: "203.0.113.7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLOUDFLARE_API_TOKEN", tc.token)
			t.Setenv("CLOUDFLARE_TARGET_DOMAIN", tc.target)

			cfg := LoadConfig()
			if tc.wantNil {
				if cfg != nil {
					t.Errorf("LoadConfig() = %+v, want nil", cfg)
				}
				return
			}
			if cfg == nil || cfg.Token != tc.token || cfg.Target != tc.target {
				t.Errorf("LoadConfig() = %+v, want token=%q target=%q", cfg, tc.token, tc.target)
			}
		})
	}
}
