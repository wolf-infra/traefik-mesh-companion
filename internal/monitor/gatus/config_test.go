package gatus

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name, url, key, auto, owner, cleanup string
		want                                 *Config
		wantErr                              string
	}{
		{name: "no URL", key: "k", auto: "true", wantErr: "GATUS_BRIDGE_URL must be set"},
		{name: "URL only", url: "http://bridge:8080", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion", Cleanup: true}},
		{name: "everything", url: "http://bridge:8080", key: "secret", auto: "true", owner: "tmc-roma", want: &Config{BridgeURL: "http://bridge:8080", APIKey: "secret", AutoEnable: true, Owner: "tmc-roma", Cleanup: true}},
		{name: "auto-enable is case-insensitive", url: "http://bridge:8080", auto: "TRUE", want: &Config{BridgeURL: "http://bridge:8080", AutoEnable: true, Owner: "traefik-mesh-companion", Cleanup: true}},
		{name: "auto-enable 1", url: "http://bridge:8080", auto: "1", want: &Config{BridgeURL: "http://bridge:8080", AutoEnable: true, Owner: "traefik-mesh-companion", Cleanup: true}},
		{name: "auto-enable false", url: "http://bridge:8080", auto: "false", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion", Cleanup: true}},
		{name: "auto-enable not a boolean", url: "http://bridge:8080", auto: "yes", wantErr: `GATUS_AUTO_ENABLE="yes" is not a boolean (expected true or false, also 1 or 0)`},
		{name: "cleanup off", url: "http://bridge:8080", cleanup: "false", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion"}},
		{name: "cleanup 1", url: "http://bridge:8080", cleanup: "1", want: &Config{BridgeURL: "http://bridge:8080", Owner: "traefik-mesh-companion", Cleanup: true}},
		{name: "cleanup not a boolean", url: "http://bridge:8080", cleanup: "yes", wantErr: `GATUS_CLEANUP="yes" is not a boolean (expected true or false, also 1 or 0)`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GATUS_BRIDGE_URL", tc.url)
			t.Setenv("GATUS_API_KEY", tc.key)
			t.Setenv("GATUS_AUTO_ENABLE", tc.auto)
			t.Setenv("GATUS_OWNER", tc.owner)
			t.Setenv("GATUS_CLEANUP", tc.cleanup)
			got, err := LoadConfig()
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Errorf("LoadConfig() = %+v, %v; want error %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil || *got != *tc.want {
				t.Errorf("LoadConfig() = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}
