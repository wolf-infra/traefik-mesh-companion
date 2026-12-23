package gatus

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name, url, key, auto, owner string
		want                        *Config
	}{
		{name: "no URL", key: "k", auto: "true", want: nil},
		{name: "URL only", url: "http://bridge:8080", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion"}},
		{name: "everything", url: "http://bridge:8080", key: "secret", auto: "true", owner: "tmc-roma", want: &Config{BridgeURL: "http://bridge:8080", APIKey: "secret", AutoEnable: true, Owner: "tmc-roma"}},
		{name: "auto-enable must be exactly true", url: "http://bridge:8080", auto: "TRUE", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion"}},
		{name: "auto-enable false", url: "http://bridge:8080", auto: "false", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GATUS_BRIDGE_URL", tc.url)
			t.Setenv("GATUS_API_KEY", tc.key)
			t.Setenv("GATUS_AUTO_ENABLE", tc.auto)
			t.Setenv("GATUS_OWNER", tc.owner)
			got := LoadConfig()
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("LoadConfig() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
