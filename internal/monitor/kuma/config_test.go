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

func TestLoadConfigRequiresCredentials(t *testing.T) {
	full := map[string]string{"KUMA_URL": "http://kuma", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p"}
	for _, missing := range []string{"KUMA_URL", "KUMA_USERNAME", "KUMA_PASSWORD"} {
		env := map[string]string{}
		for k, v := range full {
			if k != missing {
				env[k] = v
			}
		}
		setEnv(t, env)
		if cfg := LoadConfig(); cfg != nil {
			t.Errorf("without %s: LoadConfig() = %+v, want nil", missing, cfg)
		}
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
	if got := LoadConfig(); !reflect.DeepEqual(got, want) {
		t.Errorf("LoadConfig() =\n %+v\nwant\n %+v", got, want)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	setEnv(t, map[string]string{
		"KUMA_URL": "http://kuma", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p",
		"KUMA_AUTO_ENABLE":                   "true",
		"KUMA_AUTOSETUP":                     "true",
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
	if got := LoadConfig(); !reflect.DeepEqual(got, want) {
		t.Errorf("LoadConfig() =\n %+v\nwant\n %+v", got, want)
	}
}

func TestCheckConfig(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{"off", map[string]string{}, false},
		{"off without credentials", map[string]string{"KUMA_AUTOSETUP": "false"}, false},
		{"on with credentials", map[string]string{"KUMA_AUTOSETUP": "true", "KUMA_USERNAME": "u", "KUMA_PASSWORD": "p"}, false},
		{"on without username", map[string]string{"KUMA_AUTOSETUP": "true", "KUMA_PASSWORD": "p"}, true},
		{"on without password", map[string]string{"KUMA_AUTOSETUP": "true", "KUMA_USERNAME": "u"}, true},
		{"standalone client needs no token", map[string]string{"KUMA_COORDINATOR_MODE": "client"}, false},
		{"server without token", map[string]string{"KUMA_COORDINATOR_MODE": "SERVER"}, true},
		{"server with token", map[string]string{"KUMA_COORDINATOR_MODE": "server", "KUMA_COORDINATOR_TOKEN": "t"}, false},
		{"remote client without token", map[string]string{"KUMA_COORDINATOR_URL": "http://roma:8081"}, true},
		{"remote client with token", map[string]string{"KUMA_COORDINATOR_URL": "http://roma:8081", "KUMA_COORDINATOR_TOKEN": "t"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, tc.env)
			if err := CheckConfig(); (err != nil) != tc.wantErr {
				t.Errorf("CheckConfig() = %v, want error %v", err, tc.wantErr)
			}
		})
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

func TestGetEnvInts(t *testing.T) {
	tests := []struct {
		value string
		want  int64
	}{
		{"42", 42}, {"0", 0}, {"-5", -5}, {"", 9}, {"abc", 9}, {"4.2", 9}, {" 42", 9},
		{"9223372036854775807", 9223372036854775807}, {"9223372036854775808", 9},
	}
	for _, tc := range tests {
		t.Setenv("TEST_INT", tc.value)
		if got := getEnvInt64("TEST_INT", 9); got != tc.want {
			t.Errorf("getEnvInt64(%q) = %d, want %d", tc.value, got, tc.want)
		}
		if tc.want == int64(int(tc.want)) {
			if got := getEnvInt("TEST_INT", 9); int64(got) != tc.want {
				t.Errorf("getEnvInt(%q) = %d, want %d", tc.value, got, tc.want)
			}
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
