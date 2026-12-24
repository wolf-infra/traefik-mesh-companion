package gatus

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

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

// The README says managed=false ignores a router everywhere and it "gets no monitor";
// Kuma and DNS honour it, Gatus must too.
func TestManagedFalseSkipsGatus(t *testing.T) {
	for _, labels := range []map[string]string{
		{"traefik.http.routers.web.rule": "Host(`web.example.com`)", "mesh.managed": "false"},
		{"traefik.http.routers.web.rule": "Host(`web.example.com`)", "mesh.routers.web.managed": "false"},
		{"traefik.http.routers.web.rule": "Host(`web.example.com`)", "mesh.managed": "0"},
	} {
		f, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		if err := c.Process([]core.Service{svc("web", labels)}); err != nil {
			t.Fatal(err)
		}
		if got := f.state(); got != nil {
			t.Errorf("%v with GATUS_AUTO_ENABLE=true: endpoints = %v, want none", labels, got)
		}
	}
}

// Label booleans should accept what env-var booleans accept (config.ParseBool).
func TestGatusBooleanLabelSpellings(t *testing.T) {
	for _, v := range []string{"True", "1", "TRUE", "t"} {
		t.Run("enable="+v, func(t *testing.T) {
			f, srv := newFakeBridge(t)
			c := newTestClient(srv, false, false)
			s := svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)", "mesh.gatus.enable": v})
			if err := c.Process([]core.Service{s}); err != nil {
				t.Fatal(err)
			}
			if got := f.state(); len(got) != 1 {
				t.Errorf("mesh.gatus.enable=%q: endpoints = %v, want one", v, got)
			}
		})
		t.Run("insecure="+v, func(t *testing.T) {
			s := core.Service{Name: "svc", Labels: map[string]string{"mesh.gatus.insecure": v}}
			p := (&Client{}).buildPayload(s, core.Router{Name: "web", Hosts: []string{"app.local"}})
			if p.Client == nil || !p.Client.Insecure {
				t.Errorf("mesh.gatus.insecure=%q: client = %+v", v, p.Client)
			}
		})
	}
}

// An unparseable boolean must not silently become false: warn, naming the router and label.
func TestGatusInvalidBooleanLabelWarns(t *testing.T) {
	t.Run("enable", func(t *testing.T) {
		logs := captureWarnings(t)
		_, srv := newFakeBridge(t)
		c := newTestClient(srv, true, false)
		s := svc("web", map[string]string{"traefik.http.routers.web.rule": "Host(`web.example.com`)", "mesh.routers.web.gatus.enable": "yes"})
		_ = c.Process([]core.Service{s})
		if out := logs.String(); !strings.Contains(out, "web") || !strings.Contains(out, "enable") {
			t.Errorf("no warning naming router and enable, logs: %q", out)
		}
	})
	t.Run("insecure", func(t *testing.T) {
		logs := captureWarnings(t)
		s := core.Service{Name: "svc", Labels: map[string]string{"mesh.routers.web.gatus.insecure": "yes"}}
		(&Client{}).buildPayload(s, core.Router{Name: "web", Hosts: []string{"app.local"}})
		if out := logs.String(); !strings.Contains(out, "web") || !strings.Contains(out, "insecure") {
			t.Errorf("no warning naming router and insecure, logs: %q", out)
		}
	})
}
