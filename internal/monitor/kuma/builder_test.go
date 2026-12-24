package kuma

import (
	"reflect"
	"testing"

	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

func TestBuildHTTPMonitor(t *testing.T) {
	mockCfg := &Config{
		DefaultInterval:            60,
		DefaultMaxRetries:          3,
		DefaultAcceptedStatusCodes: []string{"200-299"},
	}

	svc := core.Service{
		Name: "backend-api",
		Labels: map[string]string{
			"mesh.routers.api.kuma.name":                  "My Awesome API",
			"mesh.routers.api.kuma.method":                "post",
			"mesh.routers.api.kuma.interval":              "120",
			"mesh.routers.api.kuma.accepted_status_codes": "200-299, 401",
			"mesh.routers.api.kuma.ignore_tls":            "true",
		},
	}
	router := core.Router{Name: "api"}
	resolvedURL := "https://api.wolf-infra.local"

	mon := buildHTTPMonitor(mockCfg, svc, router, resolvedURL)

	// Check basic overrides
	if mon.Name != "My Awesome API" {
		t.Errorf("Expected Name 'My Awesome API', got '%s'", mon.Name)
	}
	if mon.URL != resolvedURL {
		t.Errorf("Expected URL '%s', got '%s'", resolvedURL, mon.URL)
	}

	// Check type conversions
	if mon.Method != "POST" { // Should auto-capitalize
		t.Errorf("Expected Method 'POST', got '%s'", mon.Method)
	}
	if mon.Interval != 120 {
		t.Errorf("Expected Interval 120, got %d", mon.Interval)
	}
	if !mon.IgnoreTLS {
		t.Errorf("Expected IgnoreTLS to be true")
	}

	// Check slice parsing
	expectedCodes := []string{"200-299", "401"}
	if !reflect.DeepEqual(mon.AcceptedStatusCodes, expectedCodes) {
		t.Errorf("Expected codes %v, got %v", expectedCodes, mon.AcceptedStatusCodes)
	}
}

func TestBuildHTTPMonitorTable(t *testing.T) {
	cfg := &Config{
		DefaultInterval: 60, DefaultMaxRetries: 3, DefaultRetryInterval: 45,
		DefaultAcceptedStatusCodes: []string{"200-299"}, DefaultMaxRedirects: 2,
	}
	router := core.Router{Name: "web"}
	str := func(s string) *string { return &s }

	tests := []struct {
		name   string
		labels map[string]string
		check  func(t *testing.T, m *monitor.HTTP)
	}{
		{"defaults from config", nil, func(t *testing.T, m *monitor.HTTP) {
			if m.Name != "svc (web)" || m.URL != "https://x" || m.Method != "GET" || !m.IsActive {
				t.Errorf("base fields: %+v", m)
			}
			if m.Interval != 60 || m.MaxRetries != 3 || m.RetryInterval != 45 || m.MaxRedirects != 2 {
				t.Errorf("numbers: interval=%d retries=%d retryInterval=%d redirects=%d", m.Interval, m.MaxRetries, m.RetryInterval, m.MaxRedirects)
			}
			if !reflect.DeepEqual(m.AcceptedStatusCodes, []string{"200-299"}) || m.IgnoreTLS || m.UpsideDown || m.Description != nil {
				t.Errorf("flags: %+v", m)
			}
		}},
		{"every string override", map[string]string{
			"mesh.kuma.description":     "Front door",
			"mesh.kuma.method":          "head",
			"mesh.kuma.body":            `{"ping":true}`,
			"mesh.kuma.headers":         `{"X-Probe":"1"}`,
			"mesh.kuma.basic_auth_user": "probe",
			"mesh.kuma.basic_auth_pass": "secret",
		}, func(t *testing.T, m *monitor.HTTP) {
			if !reflect.DeepEqual(m.Description, str("Front door")) || m.Method != "HEAD" || m.Body != `{"ping":true}` ||
				m.Headers != `{"X-Probe":"1"}` || m.BasicAuthUser != "probe" || m.BasicAuthPass != "secret" {
				t.Errorf("overrides not applied: %+v", m)
			}
		}},
		{"boolean overrides are case-insensitive", map[string]string{
			"mesh.kuma.ignore_tls": "TRUE", "mesh.kuma.upside_down": "True",
		}, func(t *testing.T, m *monitor.HTTP) {
			if !m.IgnoreTLS || !m.UpsideDown {
				t.Errorf("ignoreTLS=%v upsideDown=%v", m.IgnoreTLS, m.UpsideDown)
			}
		}},
		{"booleans parse like settings, unreadable ones keep the default", map[string]string{
			"mesh.kuma.ignore_tls": "yes", "mesh.kuma.upside_down": "1",
		}, func(t *testing.T, m *monitor.HTTP) {
			if m.IgnoreTLS || !m.UpsideDown {
				t.Errorf("ignoreTLS=%v upsideDown=%v", m.IgnoreTLS, m.UpsideDown)
			}
		}},
		{"numeric overrides", map[string]string{
			"mesh.kuma.interval": "20", "mesh.kuma.retry_interval": "10", "mesh.kuma.max_retries": "0",
		}, func(t *testing.T, m *monitor.HTTP) {
			if m.Interval != 20 || m.RetryInterval != 10 || m.MaxRetries != 0 {
				t.Errorf("interval=%d retryInterval=%d retries=%d", m.Interval, m.RetryInterval, m.MaxRetries)
			}
		}},
		{"invalid numbers keep the defaults", map[string]string{
			"mesh.kuma.interval": "1m", "mesh.kuma.retry_interval": "ten", "mesh.kuma.max_retries": "3.5",
		}, func(t *testing.T, m *monitor.HTTP) {
			if m.Interval != 60 || m.RetryInterval != 45 || m.MaxRetries != 3 {
				t.Errorf("interval=%d retryInterval=%d retries=%d", m.Interval, m.RetryInterval, m.MaxRetries)
			}
		}},
		{"status codes are trimmed and empty ones dropped", map[string]string{
			"mesh.kuma.accepted_status_codes": " 200-299 ,, 401 ,",
		}, func(t *testing.T, m *monitor.HTTP) {
			if !reflect.DeepEqual(m.AcceptedStatusCodes, []string{"200-299", "401"}) {
				t.Errorf("codes = %v", m.AcceptedStatusCodes)
			}
		}},
		{"only empty status codes keep the defaults", map[string]string{
			"mesh.kuma.accepted_status_codes": " , ",
		}, func(t *testing.T, m *monitor.HTTP) {
			if !reflect.DeepEqual(m.AcceptedStatusCodes, []string{"200-299"}) {
				t.Errorf("codes = %v", m.AcceptedStatusCodes)
			}
		}},
		{"router-level name beats the service name", map[string]string{
			"mesh.kuma.name": "Service", "mesh.routers.web.kuma.name": "Router",
		}, func(t *testing.T, m *monitor.HTTP) {
			if m.Name != "Router" {
				t.Errorf("name = %q", m.Name)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, buildHTTPMonitor(cfg, core.Service{Name: "svc", Labels: tc.labels}, router, "https://x"))
		})
	}
}

func TestBuildHTTPMonitorDoesNotShareConfigSlices(t *testing.T) {
	cfg := &Config{DefaultAcceptedStatusCodes: []string{"200-299"}}
	m := buildHTTPMonitor(cfg, core.Service{Name: "svc"}, core.Router{Name: "web"}, "https://x")
	m.AcceptedStatusCodes[0] = "500"
	if cfg.DefaultAcceptedStatusCodes[0] != "200-299" {
		t.Error("editing a monitor changed the config defaults")
	}
}

func TestFormatTitleFromSlug(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"status-page", "Status Page"},
		{"internal-core-api", "Internal Core Api"},
		{"", ""},
		{"simple", "Simple"},
		{"already-Title", "Already Title"},
		{"double--dash", "Double  Dash"},
		{"-leading", " Leading"},
		{"école-été", "École Été"},
		{"v2-api", "V2 Api"},
	}

	for _, tt := range tests {
		actual := formatTitleFromSlug(tt.input)
		if actual != tt.expected {
			t.Errorf("formatTitleFromSlug(%q): expected %q, got %q", tt.input, tt.expected, actual)
		}
	}
}
