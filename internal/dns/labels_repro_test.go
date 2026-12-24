package provider

import (
	"bytes"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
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

func router(labels map[string]string) []core.Service {
	labels["traefik.http.routers.edge.rule"] = "Host(`edge.zone`)"
	labels["traefik.http.routers.edge.entrypoints"] = "other"
	return []core.Service{traefik.ServiceFromLabels("svc", labels)}
}

// Label booleans should accept what env-var booleans accept (config.ParseBool).
func TestDNSBooleanLabelSpellings(t *testing.T) {
	filter := config.Pipeline{FilterLabel: entryPointsFilter, FilterValue: "https"}
	for _, v := range []string{"True", "1", "TRUE", "t"} {
		for _, scope := range []string{"internal", "external"} {
			t.Run("dns."+scope+"="+v, func(t *testing.T) {
				active, _ := SelectHosts(router(map[string]string{"mesh.dns." + scope: v}), filter, scope)
				if !reflect.DeepEqual(active, set("edge.zone")) {
					t.Errorf("mesh.dns.%s=%q did not force the host in: active = %v", scope, v, active)
				}
			})
		}
	}
	for _, v := range []string{"False", "0", "FALSE", "f"} {
		t.Run("managed="+v, func(t *testing.T) {
			active, ignored := SelectHosts(router(map[string]string{"mesh.managed": v}), config.Pipeline{}, "internal")
			if !reflect.DeepEqual(ignored, set("edge.zone")) || len(active) != 0 {
				t.Errorf("mesh.managed=%q: active = %v, ignored = %v", v, active, ignored)
			}
		})
	}
}

// An unparseable boolean must not be silently ignored: warn, naming the router and label.
func TestDNSInvalidBooleanLabelWarns(t *testing.T) {
	for _, key := range []string{"managed", "dns.internal", "dns.external"} {
		t.Run(key, func(t *testing.T) {
			logs := captureWarnings(t)
			scope := strings.TrimPrefix(key, "dns.")
			if key == "managed" {
				scope = "internal"
			}
			SelectHosts(router(map[string]string{"mesh.routers.edge." + key: "yes"}), config.Pipeline{}, scope)
			if out := logs.String(); !strings.Contains(out, "edge") || !strings.Contains(out, key) {
				t.Errorf("no warning naming router and %q, logs: %q", key, out)
			}
		})
	}
}
