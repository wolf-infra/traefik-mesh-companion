package gatus

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name, url, key, auto string
		want                 *Config
	}{
		{name: "no URL", key: "k", auto: "true", want: nil},
		{name: "URL only", url: "http://bridge:8080", want: &Config{BridgeURL: "http://bridge:8080"}},
		{name: "everything", url: "http://bridge:8080", key: "secret", auto: "true", want: &Config{BridgeURL: "http://bridge:8080", APIKey: "secret", AutoEnable: true}},
		{name: "auto-enable must be exactly true", url: "http://bridge:8080", auto: "TRUE", want: &Config{BridgeURL: "http://bridge:8080"}},
		{name: "auto-enable false", url: "http://bridge:8080", auto: "false", want: &Config{BridgeURL: "http://bridge:8080"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GATUS_BRIDGE_URL", tc.url)
			t.Setenv("GATUS_API_KEY", tc.key)
			t.Setenv("GATUS_AUTO_ENABLE", tc.auto)
			got := LoadConfig()
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("LoadConfig() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
