package netbird

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	const missing = "NETBIRD_API_TOKEN and NETBIRD_TARGET_IP must both be set"
	tests := []struct {
		name    string
		token   string
		target  string
		url     string
		wantErr string
		wantURL string
	}{
		{name: "nothing set", wantErr: missing},
		{name: "token without target", token: "secret", wantErr: missing},
		{name: "target without token", target: "100.64.0.1", wantErr: missing},
		{name: "hostname target", token: "secret", target: "mesh.lan", wantErr: `NETBIRD_TARGET_IP="mesh.lan" is not an IPv4 address`},
		{name: "IPv6 target", token: "secret", target: "fd00::1", wantErr: `NETBIRD_TARGET_IP="fd00::1" is not an IPv4 address`},
		{name: "IPv4-mapped IPv6 target", token: "secret", target: "::ffff:100.64.0.1", wantErr: `NETBIRD_TARGET_IP="::ffff:100.64.0.1" is not an IPv4 address`},
		{name: "defaults to NetBird cloud", token: "secret", target: "100.64.0.1", wantURL: "https://api.netbird.io/api"},
		{name: "custom URL", token: "secret", target: "100.64.0.1", url: "http://nb.lan/api", wantURL: "http://nb.lan/api"},
		{name: "trailing slashes are trimmed", token: "secret", target: "100.64.0.1", url: "http://nb.lan/api//", wantURL: "http://nb.lan/api"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NETBIRD_API_TOKEN", tc.token)
			t.Setenv("NETBIRD_TARGET_IP", tc.target)
			t.Setenv("NETBIRD_API_URL", tc.url)

			cfg, err := LoadConfig()
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Errorf("LoadConfig() = %+v, %v; want error %q", cfg, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig() = %v", err)
			}
			if cfg.Token != tc.token || cfg.Target != tc.target || cfg.APIURL != tc.wantURL {
				t.Errorf("LoadConfig() = %+v, want token=%q target=%q url=%q", cfg, tc.token, tc.target, tc.wantURL)
			}
		})
	}
}
