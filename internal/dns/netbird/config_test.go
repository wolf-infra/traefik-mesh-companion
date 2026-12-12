package netbird

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		target  string
		url     string
		wantNil bool
		wantURL string
	}{
		{name: "nothing set", wantNil: true},
		{name: "token without target", token: "secret", wantNil: true},
		{name: "target without token", target: "100.64.0.1", wantNil: true},
		{name: "defaults to NetBird cloud", token: "secret", target: "100.64.0.1", wantURL: "https://api.netbird.io/api"},
		{name: "custom URL", token: "secret", target: "100.64.0.1", url: "http://nb.lan/api", wantURL: "http://nb.lan/api"},
		{name: "trailing slashes are trimmed", token: "secret", target: "100.64.0.1", url: "http://nb.lan/api//", wantURL: "http://nb.lan/api"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NETBIRD_API_TOKEN", tc.token)
			t.Setenv("NETBIRD_TARGET_IP", tc.target)
			t.Setenv("NETBIRD_API_URL", tc.url)

			cfg := LoadConfig()
			if tc.wantNil {
				if cfg != nil {
					t.Errorf("LoadConfig() = %+v, want nil", cfg)
				}
				return
			}
			if cfg == nil {
				t.Fatal("LoadConfig() = nil")
			}
			if cfg.Token != tc.token || cfg.Target != tc.target || cfg.APIURL != tc.wantURL {
				t.Errorf("LoadConfig() = %+v, want token=%q target=%q url=%q", cfg, tc.token, tc.target, tc.wantURL)
			}
		})
	}
}
