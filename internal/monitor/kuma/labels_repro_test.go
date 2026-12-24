package kuma

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// captureWarnings routes slog warnings into a buffer for the duration of the test.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// mesh.managed only opts a router out (DNS ignores managed=true, Gatus ignores it entirely):
// it must not opt a router into Kuma when KUMA_AUTO_ENABLE=false.
func TestManagedTrueDoesNotEnableKuma(t *testing.T) {
	for _, labels := range []map[string]string{
		{"mesh.managed": "true"},
		{"mesh.routers.web.managed": "true"},
	} {
		if isEnabled(core.Service{Labels: labels}, "web", false) {
			t.Errorf("%v with KUMA_AUTO_ENABLE=false enabled a monitor", labels)
		}
	}
}

// Label booleans should accept what env-var booleans accept (config.ParseBool).
func TestKumaBooleanLabelSpellings(t *testing.T) {
	for _, v := range []string{"True", "1", "TRUE", "t"} {
		t.Run("enable="+v, func(t *testing.T) {
			if !isEnabled(core.Service{Labels: map[string]string{"mesh.kuma.enable": v}}, "web", false) {
				t.Errorf("mesh.kuma.enable=%q did not enable", v)
			}
		})
		t.Run("ignore_tls,upside_down="+v, func(t *testing.T) {
			svc := core.Service{Name: "svc", Labels: map[string]string{"mesh.kuma.ignore_tls": v, "mesh.kuma.upside_down": v}}
			m := buildHTTPMonitor(&Config{}, svc, core.Router{Name: "web"}, "https://x")
			if !m.IgnoreTLS || !m.UpsideDown {
				t.Errorf("value %q: ignoreTLS=%v upsideDown=%v", v, m.IgnoreTLS, m.UpsideDown)
			}
		})
		t.Run("hide_status="+v, func(t *testing.T) {
			f := newFakeKuma()
			f.addPage("home", groupOf("Services", 1))
			m := newPages(f, "home", "")
			_ = m.SyncState(context.Background())
			f.takeCalls()
			if _, err := m.ProcessStatusPages(context.Background(), 5, "mon", nil, map[string]string{"mesh.kuma.hide_status": v}); err != nil {
				t.Fatal(err)
			}
			if got := f.countCalls("SaveStatusPage"); got != 0 {
				t.Errorf("hide_status=%q still attached the monitor (%d saves)", v, got)
			}
		})
	}
	for _, v := range []string{"False", "0", "FALSE", "f"} {
		t.Run("managed="+v, func(t *testing.T) {
			if isEnabled(core.Service{Labels: map[string]string{"mesh.managed": v}}, "web", true) {
				t.Errorf("mesh.managed=%q did not opt out", v)
			}
		})
	}
}

// An unparseable boolean must not silently become false: warn, naming the router and label.
func TestKumaInvalidBooleanLabelWarns(t *testing.T) {
	for _, key := range []string{"enable", "managed"} {
		t.Run(key, func(t *testing.T) {
			logs := captureWarnings(t)
			label := "mesh.routers.web.kuma." + key
			if key == "managed" {
				label = "mesh.routers.web.managed"
			}
			isEnabled(core.Service{Labels: map[string]string{label: "yes"}}, "web", true)
			if out := logs.String(); !strings.Contains(out, "web") || !strings.Contains(out, key) {
				t.Errorf("no warning naming router and %q, logs: %q", key, out)
			}
		})
	}
	for _, key := range []string{"ignore_tls", "upside_down"} {
		t.Run(key, func(t *testing.T) {
			logs := captureWarnings(t)
			svc := core.Service{Name: "svc", Labels: map[string]string{"mesh.routers.web.kuma." + key: "yes"}}
			buildHTTPMonitor(&Config{}, svc, core.Router{Name: "web"}, "https://x")
			if out := logs.String(); !strings.Contains(out, "web") || !strings.Contains(out, key) {
				t.Errorf("no warning naming router and %q, logs: %q", key, out)
			}
		})
	}
	t.Run("hide_status", func(t *testing.T) {
		logs := captureWarnings(t)
		m := newPages(newFakeKuma(), "home", "")
		_, _ = m.ProcessStatusPages(context.Background(), 5, "mon", nil, map[string]string{"mesh.kuma.hide_status": "yes"})
		if out := logs.String(); !strings.Contains(out, "hide_status") {
			t.Errorf("no warning naming hide_status, logs: %q", out)
		}
	})
}

// pages, group, tags and hide_status follow the router > service hierarchy like every other label.
func TestStatusLabelsFollowHierarchy(t *testing.T) {
	svc := core.Service{Labels: map[string]string{
		"mesh.kuma.pages":                   "public",
		"mesh.routers.web.kuma.pages":       "lab:Apps",
		"mesh.group":                        "Databases",
		"mesh.kuma.tags":                    "prod",
		"mesh.routers.web.kuma.hide_status": "1",
		"traefik.http.routers.web.rule":     "Host(`x`)",
	}}
	want := map[string]string{
		"mesh.kuma.pages":       "lab:Apps",
		"mesh.kuma.group":       "Databases",
		"mesh.kuma.tags":        "prod",
		"mesh.kuma.hide_status": "true",
	}
	if got := statusLabels(svc, "web"); !reflect.DeepEqual(got, want) {
		t.Errorf("web: %v, want %v", got, want)
	}
	if got := statusLabels(svc, "default")["mesh.kuma.pages"]; got != "public" {
		t.Errorf("default router pages = %q, want the service label", got)
	}
}

// Invalid numeric labels keep the default (negatives included) and log a warning.
func TestKumaInvalidNumericLabelWarns(t *testing.T) {
	cfg := &Config{DefaultInterval: 60, DefaultMaxRetries: 3, DefaultRetryInterval: 45}
	isDefault := map[string]func(m *monitor.HTTP) bool{
		"interval":       func(m *monitor.HTTP) bool { return m.Interval == 60 },
		"max_retries":    func(m *monitor.HTTP) bool { return m.MaxRetries == 3 },
		"retry_interval": func(m *monitor.HTTP) bool { return m.RetryInterval == 45 },
	}
	for key, keptDefault := range isDefault {
		for _, v := range []string{"30s", "abc", "-5"} {
			t.Run(key+"="+v, func(t *testing.T) {
				logs := captureWarnings(t)
				svc := core.Service{Name: "svc", Labels: map[string]string{"mesh.routers.web.kuma." + key: v}}
				m := buildHTTPMonitor(cfg, svc, core.Router{Name: "web"}, "https://x")
				if !keptDefault(m) {
					t.Errorf("%s=%q was applied: interval=%d retries=%d retryInterval=%d", key, v, m.Interval, m.MaxRetries, m.RetryInterval)
				}
				if out := logs.String(); !strings.Contains(out, "web") || !strings.Contains(out, key) {
					t.Errorf("no warning naming router and %q, logs: %q", key, out)
				}
			})
		}
	}
}
