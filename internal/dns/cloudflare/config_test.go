package cloudflare

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		target  string
		wantErr bool
	}{
		{name: "nothing set", wantErr: true},
		{name: "token without target", token: "cf-token", wantErr: true},
		{name: "target without token", target: "tunnel.example.net", wantErr: true},
		{name: "hostname target", token: "cf-token", target: "tunnel.example.net"},
		{name: "IP target", token: "cf-token", target: "203.0.113.7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLOUDFLARE_API_TOKEN", tc.token)
			t.Setenv("CLOUDFLARE_TARGET_DOMAIN", tc.target)

			cfg, err := LoadConfig()
			if tc.wantErr {
				if want := "CLOUDFLARE_API_TOKEN and CLOUDFLARE_TARGET_DOMAIN must both be set"; err == nil || err.Error() != want {
					t.Errorf("LoadConfig() = %+v, %v; want error %q", cfg, err, want)
				}
				return
			}
			if err != nil || cfg.Token != tc.token || cfg.Target != tc.target {
				t.Errorf("LoadConfig() = %+v, %v; want token=%q target=%q", cfg, err, tc.token, tc.target)
			}
		})
	}
}
