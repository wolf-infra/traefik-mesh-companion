package kuma

import (
	"reflect"
	"testing"
)

var kumaEnv = []string{
	"KUMA_URL", "KUMA_USERNAME", "KUMA_PASSWORD", "KUMA_AUTO_ENABLE", "KUMA_AUTOSETUP",
	"KUMA_COORDINATOR_MODE", "KUMA_COORDINATOR_URL", "KUMA_COORDINATOR_PORT", "KUMA_COORDINATOR_TOKEN",
	"KUMA_GLOBAL_STATUS_PAGE", "KUMA_GLOBAL_STATUS_PAGE_DOMAIN", "KUMA_DEFAULT_TAGS",
	"KUMA_DEFAULT_INTERVAL", "KUMA_DEFAULT_MAX_RETRIES", "KUMA_DEFAULT_RETRY_INTERVAL",
	"KUMA_DEFAULT_MAX_REDIRECTS", "KUMA_DEFAULT_ACCEPTED_STATUS_CODES",
}

func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range kumaEnv {
		t.Setenv(k, env[k])
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	setEnv(t, map[string]string{"KUMA_URL": "http://kuma", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p"})
	want := &Config{
		URL: "http://kuma", Username: "u", Password: "p",
		CoordinatorMode:            "client",
		CoordinatorPort:            "8080",
		GlobalStatusPageSlug:       "none",
		DefaultTags:                []string{},
		DefaultInterval:            60,
		DefaultMaxRetries:          3,
		DefaultRetryInterval:       60,
		DefaultAcceptedStatusCodes: []string{"200-299"},
	}
	if got, err := LoadConfig(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("LoadConfig() =\n %+v, %v\nwant\n %+v", got, err, want)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	setEnv(t, map[string]string{
		"KUMA_URL": "http://kuma", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p",
		"KUMA_AUTO_ENABLE":                   "1",
		"KUMA_AUTOSETUP":                     "TRUE",
		"KUMA_COORDINATOR_MODE":              "SERVER",
		"KUMA_COORDINATOR_URL":               "http://roma:8081",
		"KUMA_COORDINATOR_PORT":              "8081",
		"KUMA_COORDINATOR_TOKEN":             "s3cret",
		"KUMA_GLOBAL_STATUS_PAGE":            "home-lab",
		"KUMA_GLOBAL_STATUS_PAGE_DOMAIN":     "status.example.com",
		"KUMA_DEFAULT_TAGS":                  "roma, prod:red",
		"KUMA_DEFAULT_INTERVAL":              "30",
		"KUMA_DEFAULT_MAX_RETRIES":           "5",
		"KUMA_DEFAULT_RETRY_INTERVAL":        "15",
		"KUMA_DEFAULT_MAX_REDIRECTS":         "10",
		"KUMA_DEFAULT_ACCEPTED_STATUS_CODES": "200-299, 301",
	})
	want := &Config{
		URL: "http://kuma", Username: "u", Password: "p", AutoEnable: true, Autosetup: true,
		CoordinatorMode: "server", CoordinatorURL: "http://roma:8081", CoordinatorPort: "8081", CoordinatorToken: "s3cret",
		GlobalStatusPageSlug: "home-lab", GlobalStatusPageDomain: "status.example.com",
		DefaultTags:     []string{"roma", "prod:red"},
		DefaultInterval: 30, DefaultMaxRetries: 5, DefaultRetryInterval: 15, DefaultMaxRedirects: 10,
		DefaultAcceptedStatusCodes: []string{"200-299", "301"},
	}
	if got, err := LoadConfig(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("LoadConfig() =\n %+v, %v\nwant\n %+v", got, err, want)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	const (
		missing = "KUMA_URL, KUMA_USERNAME and KUMA_PASSWORD must all be set"
		token   = "a coordinator server or client (KUMA_COORDINATOR_MODE=server or KUMA_COORDINATOR_URL) needs KUMA_COORDINATOR_TOKEN"
	)
	tests := []struct {
		name string
		env  map[string]string // on top of a valid URL, username and password
		want string            // "" means no error
	}{
		{"valid", nil, ""},
		{"no URL", map[string]string{"KUMA_URL": ""}, missing},
		{"no username", map[string]string{"KUMA_USERNAME": ""}, missing},
		{"no password, even with autosetup", map[string]string{"KUMA_PASSWORD": "", "KUMA_AUTOSETUP": "true"}, missing},
		{"autosetup not a boolean", map[string]string{"KUMA_AUTOSETUP": "yes"},
			`KUMA_AUTOSETUP="yes" is not a boolean (expected true or false, also 1 or 0)`},
		{"auto-enable not a boolean", map[string]string{"KUMA_AUTO_ENABLE": "on"},
			`KUMA_AUTO_ENABLE="on" is not a boolean (expected true or false, also 1 or 0)`},
		{"interval not an integer", map[string]string{"KUMA_DEFAULT_INTERVAL": "60s"}, `KUMA_DEFAULT_INTERVAL="60s" is not an integer`},
		{"retries not an integer", map[string]string{"KUMA_DEFAULT_MAX_RETRIES": "three"}, `KUMA_DEFAULT_MAX_RETRIES="three" is not an integer`},
		{"retry interval not an integer", map[string]string{"KUMA_DEFAULT_RETRY_INTERVAL": "4.2"}, `KUMA_DEFAULT_RETRY_INTERVAL="4.2" is not an integer`},
		{"redirects not an integer", map[string]string{"KUMA_DEFAULT_MAX_REDIRECTS": " 1"}, `KUMA_DEFAULT_MAX_REDIRECTS=" 1" is not an integer`},
		{"interval below 1", map[string]string{"KUMA_DEFAULT_INTERVAL": "0"}, `KUMA_DEFAULT_INTERVAL=0 is too small (minimum 1)`},
		{"negative retries", map[string]string{"KUMA_DEFAULT_MAX_RETRIES": "-1"}, `KUMA_DEFAULT_MAX_RETRIES=-1 is too small (minimum 0)`},
		{"retry interval below 1", map[string]string{"KUMA_DEFAULT_RETRY_INTERVAL": "0"}, `KUMA_DEFAULT_RETRY_INTERVAL=0 is too small (minimum 1)`},
		{"negative redirects", map[string]string{"KUMA_DEFAULT_MAX_REDIRECTS": "-2"}, `KUMA_DEFAULT_MAX_REDIRECTS=-2 is too small (minimum 0)`},
		{"unknown coordinator mode", map[string]string{"KUMA_COORDINATOR_MODE": "master"}, `unknown KUMA_COORDINATOR_MODE "master" (expected server or client)`},
		{"coordinator port not a port", map[string]string{"KUMA_COORDINATOR_PORT": "80800"}, `KUMA_COORDINATOR_PORT="80800" is not a port (expected 1-65535)`},
		{"standalone client needs no token", map[string]string{"KUMA_COORDINATOR_MODE": "client"}, ""},
		{"server without token", map[string]string{"KUMA_COORDINATOR_MODE": "SERVER"}, token},
		{"server with token", map[string]string{"KUMA_COORDINATOR_MODE": "server", "KUMA_COORDINATOR_TOKEN": "t"}, ""},
		{"remote client without token", map[string]string{"KUMA_COORDINATOR_URL": "http://roma:8081"}, token},
		{"remote client with token", map[string]string{"KUMA_COORDINATOR_URL": "http://roma:8081", "KUMA_COORDINATOR_TOKEN": "t"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"KUMA_URL": "http://kuma", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p"}
			for k, v := range tc.env {
				env[k] = v
			}
			setEnv(t, env)
			got := ""
			if _, err := LoadConfig(); err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("LoadConfig() error = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCoordinatorRole(t *testing.T) {
	for want, cfg := range map[string]Config{
		"server": {CoordinatorMode: "server", CoordinatorURL: "http://roma:8081"},
		"client": {CoordinatorMode: "client", CoordinatorURL: "http://roma:8081"},
		"local":  {CoordinatorMode: "client"},
	} {
		if got := cfg.coordinatorRole(); got != want {
			t.Errorf("coordinatorRole(%+v) = %q, want %q", cfg, got, want)
		}
	}
}

func TestGetEnvString(t *testing.T) {
	t.Setenv("TEST_STRING", "hello")
	t.Setenv("TEST_EMPTY", "")
	for key, want := range map[string]string{"TEST_STRING": "hello", "TEST_EMPTY": "fb", "TEST_MISSING_XYZ": "fb"} {
		if got := getEnvString(key, "fb"); got != want {
			t.Errorf("getEnvString(%s) = %q, want %q", key, got, want)
		}
	}
}

func TestGetEnvStringSlice(t *testing.T) {
	fallback := []string{"default"}
	tests := []struct {
		value string
		want  []string
	}{
		{"tag1, tag2 , tag3", []string{"tag1", "tag2", "tag3"}},
		{"single", []string{"single"}},
		{"a,,b, ,", []string{"a", "b"}},
		{"", fallback},
		{" , ,", fallback},
	}
	for _, tc := range tests {
		t.Setenv("TEST_SLICE", tc.value)
		if got := getEnvStringSlice("TEST_SLICE", fallback); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("getEnvStringSlice(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
}
