package config

import (
	"testing"
	"time"
)

// coreEnv lists every variable Load reads.
var coreEnv = []string{
	"DRY_RUN", "CLEANUP_FORCE", "SYNC_INTERVAL", "DNS_RESYNC_INTERVAL", "DNS_OWNER", "WATCHER", "MONITOR_PROVIDER",
	"INTERNAL_PROVIDER", "INTERNAL_FILTER_LABEL", "INTERNAL_FILTER", "INTERNAL_CLEANUP",
	"EXTERNAL_PROVIDER", "EXTERNAL_FILTER_LABEL", "EXTERNAL_FILTER", "EXTERNAL_CLEANUP",
}

// load runs Load with exactly env set.
func load(t *testing.T, env map[string]string) (*Config, error) {
	t.Helper()
	for _, k := range coreEnv {
		t.Setenv(k, env[k])
	}
	return Load()
}

func mustLoad(t *testing.T, env map[string]string) *Config {
	t.Helper()
	cfg, err := load(t, env)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	return cfg
}

func TestLoad_Defaults(t *testing.T) {
	cfg := mustLoad(t, nil)

	if cfg.Watcher != "docker" {
		t.Errorf("Expected default Watcher 'docker', got '%s'", cfg.Watcher)
	}
	if cfg.Internal.FilterLabel != "" || cfg.Internal.FilterValue != "" {
		t.Errorf("Expected no internal filter by default, got %s=%s", cfg.Internal.FilterLabel, cfg.Internal.FilterValue)
	}
	if cfg.External.FilterLabel != "traefik.http.routers.*.entrypoints" || cfg.External.FilterValue != "websecure" {
		t.Errorf("Unexpected Docker external filter: %s=%s", cfg.External.FilterLabel, cfg.External.FilterValue)
	}
	if cfg.DryRun {
		t.Errorf("Expected default DryRun false")
	}
	if cfg.SyncInterval != 1*time.Minute {
		t.Errorf("Expected default SyncInterval 1m, got %v", cfg.SyncInterval)
	}
	if cfg.DNSResyncInterval != time.Hour {
		t.Errorf("Expected default DNSResyncInterval 1h, got %v", cfg.DNSResyncInterval)
	}
	if cfg.DNSOwner != "traefik-mesh-companion" {
		t.Errorf("Expected default DNSOwner 'traefik-mesh-companion', got '%s'", cfg.DNSOwner)
	}
	if cfg.MonitorProvider != "none" || cfg.Internal.Provider != "none" || cfg.External.Provider != "none" {
		t.Errorf("providers = %q %q %q, want none", cfg.Internal.Provider, cfg.External.Provider, cfg.MonitorProvider)
	}
	if cfg.Internal.Cleanup || cfg.External.Cleanup {
		t.Errorf("cleanup = %v %v, want both off", cfg.Internal.Cleanup, cfg.External.Cleanup)
	}
}

func TestLoad_Overrides(t *testing.T) {
	cfg := mustLoad(t, map[string]string{
		"DRY_RUN":           "TRUE", // case-insensitive
		"SYNC_INTERVAL":     "5m",
		"MONITOR_PROVIDER":  "kuma",
		"INTERNAL_PROVIDER": "netbird",
		"INTERNAL_CLEANUP":  "true",
		"EXTERNAL_PROVIDER": "cloudflare",
		"EXTERNAL_FILTER":   "public",
	})

	if !cfg.DryRun {
		t.Errorf("Expected DryRun true")
	}
	if cfg.SyncInterval != 5*time.Minute {
		t.Errorf("Expected SyncInterval 5m, got %v", cfg.SyncInterval)
	}
	if cfg.MonitorProvider != "kuma" || cfg.Internal.Provider != "netbird" || cfg.External.Provider != "cloudflare" {
		t.Errorf("providers = %q %q %q", cfg.Internal.Provider, cfg.External.Provider, cfg.MonitorProvider)
	}
	if !cfg.Internal.Cleanup {
		t.Errorf("Expected Internal Cleanup true")
	}
	if cfg.External.FilterValue != "public" {
		t.Errorf("Expected External Filter 'public', got '%s'", cfg.External.FilterValue)
	}
}

func TestLoad_Durations(t *testing.T) {
	for raw, want := range map[string]time.Duration{"30s": 30 * time.Second, "1h30m": 90 * time.Minute, "1ns": time.Nanosecond} {
		if got := mustLoad(t, map[string]string{"SYNC_INTERVAL": raw}).SyncInterval; got != want {
			t.Errorf("SYNC_INTERVAL=%q: got %v, want %v", raw, got, want)
		}
	}
	for raw, want := range map[string]time.Duration{"30m": 30 * time.Minute, "0": 0} { // 0 disables
		if got := mustLoad(t, map[string]string{"DNS_RESYNC_INTERVAL": raw}).DNSResyncInterval; got != want {
			t.Errorf("DNS_RESYNC_INTERVAL=%q: got %v, want %v", raw, got, want)
		}
	}
}

func TestLoad_DNSOwner(t *testing.T) {
	if got := mustLoad(t, map[string]string{"DNS_OWNER": "roma"}).DNSOwner; got != "roma" {
		t.Errorf("DNSOwner = %q, want roma", got)
	}
}

func TestLoad_KubernetesDefaults(t *testing.T) {
	cfg := mustLoad(t, map[string]string{"WATCHER": "Kubernetes"})
	if cfg.Watcher != "kubernetes" {
		t.Errorf("Expected Watcher 'kubernetes', got '%s'", cfg.Watcher)
	}
	if cfg.External.FilterLabel != "mesh.dns.external" || cfg.External.FilterValue != "true" {
		t.Errorf("Unexpected Kubernetes external filter: %s=%s", cfg.External.FilterLabel, cfg.External.FilterValue)
	}

	cfg = mustLoad(t, map[string]string{"WATCHER": "kubernetes",
		"EXTERNAL_FILTER_LABEL": "traefik.http.routers.*.entrypoints", "EXTERNAL_FILTER": "public"})
	if cfg.External.FilterLabel != "traefik.http.routers.*.entrypoints" || cfg.External.FilterValue != "public" {
		t.Errorf("Explicit filter must override Kubernetes defaults, got %s=%s", cfg.External.FilterLabel, cfg.External.FilterValue)
	}
}

func TestGetEnvOrDefault(t *testing.T) {
	t.Setenv("TEST_SET", "value")
	t.Setenv("TEST_EMPTY", "")
	tests := map[string]string{"TEST_SET": "value", "TEST_EMPTY": "fb", "TEST_UNSET_XYZ_123": "fb"}
	for key, want := range tests {
		if got := getEnvOrDefault(key, "fb"); got != want {
			t.Errorf("getEnvOrDefault(%s) = %q, want %q", key, got, want)
		}
	}
}

func TestLoad_Pipelines(t *testing.T) {
	tests := []struct {
		name  string
		env   map[string]string
		check func(t *testing.T, c *Config)
	}{
		{"providers are lowercased", map[string]string{"INTERNAL_PROVIDER": "NetBird", "EXTERNAL_PROVIDER": "CloudFlare", "MONITOR_PROVIDER": "KUMA"}, func(t *testing.T, c *Config) {
			if c.Internal.Provider != "netbird" || c.External.Provider != "cloudflare" || c.MonitorProvider != "kuma" {
				t.Errorf("providers = %q %q %q", c.Internal.Provider, c.External.Provider, c.MonitorProvider)
			}
		}},
		{"cleanup flags take any ParseBool spelling", map[string]string{"INTERNAL_CLEANUP": "TRUE", "EXTERNAL_CLEANUP": "0"}, func(t *testing.T, c *Config) {
			if !c.Internal.Cleanup || c.External.Cleanup {
				t.Errorf("cleanup = %v %v, want true false", c.Internal.Cleanup, c.External.Cleanup)
			}
		}},
		{"internal filter label and value", map[string]string{"INTERNAL_FILTER_LABEL": "mesh.scope", "INTERNAL_FILTER": "lan"}, func(t *testing.T, c *Config) {
			if c.Internal.FilterLabel != "mesh.scope" || c.Internal.FilterValue != "lan" {
				t.Errorf("internal filter = %s=%s", c.Internal.FilterLabel, c.Internal.FilterValue)
			}
		}},
		{"DRY_RUN=1 enables dry run", map[string]string{"DRY_RUN": "1"}, func(t *testing.T, c *Config) {
			if !c.DryRun {
				t.Error("DRY_RUN=1 must enable dry run")
			}
		}},
		{"DRY_RUN=false runs live", map[string]string{"DRY_RUN": "false"}, func(t *testing.T, c *Config) {
			if c.DryRun {
				t.Error("DRY_RUN=false must run live")
			}
		}},
		{"an unreadable DRY_RUN fails safe into dry run", map[string]string{"DRY_RUN": "yes"}, func(t *testing.T, c *Config) {
			if !c.DryRun {
				t.Error("DRY_RUN=yes must not run live")
			}
		}},
		{"CLEANUP_FORCE reads ParseBool", map[string]string{"CLEANUP_FORCE": "T"}, func(t *testing.T, c *Config) {
			if !c.CleanupForce {
				t.Error("CLEANUP_FORCE=T must skip the brake")
			}
		}},
		{"watcher is lowercased but not validated here", map[string]string{"WATCHER": "Podman"}, func(t *testing.T, c *Config) {
			if c.Watcher != "podman" {
				t.Errorf("watcher = %q", c.Watcher)
			}
		}},
		{"kubernetes keeps an explicit external label with the default value", map[string]string{"WATCHER": "kubernetes", "EXTERNAL_FILTER_LABEL": "mesh.public"}, func(t *testing.T, c *Config) {
			if c.External.FilterLabel != "mesh.public" || c.External.FilterValue != "true" {
				t.Errorf("external filter = %s=%s", c.External.FilterLabel, c.External.FilterValue)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, mustLoad(t, tc.env))
		})
	}
}

func TestLoad_Invalid(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string // exact error
	}{
		{"unknown internal provider", map[string]string{"INTERNAL_PROVIDER": "adguard"},
			`unknown INTERNAL_PROVIDER "adguard" (expected netbird or none)`},
		{"unknown external provider", map[string]string{"EXTERNAL_PROVIDER": "route53"},
			`unknown EXTERNAL_PROVIDER "route53" (expected cloudflare or none)`},
		{"unknown monitor provider", map[string]string{"MONITOR_PROVIDER": "Nagios"},
			`unknown MONITOR_PROVIDER "nagios" (expected kuma, gatus or none)`},
		{"unparseable sync interval", map[string]string{"SYNC_INTERVAL": "30"},
			`SYNC_INTERVAL="30" is not a duration (expected e.g. 30s, 5m or 1h)`},
		{"zero sync interval", map[string]string{"SYNC_INTERVAL": "0s"}, "SYNC_INTERVAL must be greater than 0"},
		{"negative sync interval", map[string]string{"SYNC_INTERVAL": "-1m"},
			`SYNC_INTERVAL="-1m" is not a duration (expected e.g. 30s, 5m or 1h)`},
		{"unparseable resync interval", map[string]string{"DNS_RESYNC_INTERVAL": "daily"},
			`DNS_RESYNC_INTERVAL="daily" is not a duration (expected e.g. 30s, 5m or 1h)`},
		{"invalid CLEANUP_FORCE", map[string]string{"CLEANUP_FORCE": "yes"},
			`CLEANUP_FORCE="yes" is not a boolean (expected true or false, also 1 or 0)`},
		{"invalid cleanup boolean", map[string]string{"EXTERNAL_CLEANUP": "yes"},
			`EXTERNAL_CLEANUP="yes" is not a boolean (expected true or false, also 1 or 0)`},
		{"internal filter label without a value", map[string]string{"INTERNAL_FILTER_LABEL": "mesh.scope"},
			"INTERNAL_FILTER_LABEL and INTERNAL_FILTER must be set together"},
		{"internal filter value without a label", map[string]string{"INTERNAL_FILTER": "lan"},
			"INTERNAL_FILTER_LABEL and INTERNAL_FILTER must be set together"},
		{"every problem is reported at once", map[string]string{"INTERNAL_CLEANUP": "on", "MONITOR_PROVIDER": "x"},
			`INTERNAL_CLEANUP="on" is not a boolean (expected true or false, also 1 or 0); ` +
				`unknown MONITOR_PROVIDER "x" (expected kuma, gatus or none)`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := load(t, tc.env)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("Load() = %+v, %v; want error %q", cfg, err, tc.want)
			}
		})
	}
}

func TestPipelineFilter(t *testing.T) {
	if got := (Pipeline{}).Filter(); got != "every router" {
		t.Errorf("Filter() = %q", got)
	}
	if got := (Pipeline{FilterLabel: "mesh.scope", FilterValue: "lan,wan"}).Filter(); got != "mesh.scope=lan,wan" {
		t.Errorf("Filter() = %q", got)
	}
}
