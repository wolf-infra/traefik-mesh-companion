package config

import (
	"testing"
	"time"
)

func TestLoad_Defaults(t *testing.T) {
	// Wipe any existing environment variables to ensure we test pure defaults
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("DRY_RUN", "")
	t.Setenv("SYNC_INTERVAL", "")
	t.Setenv("DNS_RESYNC_INTERVAL", "")
	t.Setenv("MONITOR_PROVIDER", "")
	t.Setenv("INTERNAL_PROVIDER", "")
	t.Setenv("EXTERNAL_PROVIDER", "")
	t.Setenv("WATCHER", "")
	t.Setenv("INTERNAL_FILTER_LABEL", "")
	t.Setenv("EXTERNAL_FILTER_LABEL", "")
	t.Setenv("EXTERNAL_FILTER", "")

	cfg := Load()

	if cfg.Watcher != "docker" {
		t.Errorf("Expected default Watcher 'docker', got '%s'", cfg.Watcher)
	}
	if cfg.Internal.FilterLabel != "" {
		t.Errorf("Expected no internal filter label by default, got '%s'", cfg.Internal.FilterLabel)
	}
	if cfg.External.FilterLabel != "traefik.http.routers.*.entrypoints" || cfg.External.FilterValue != "https" {
		t.Errorf("Unexpected Docker external filter: %s=%s", cfg.External.FilterLabel, cfg.External.FilterValue)
	}

	// Core Defaults
	if cfg.LogLevel != "info" {
		t.Errorf("Expected default LogLevel 'info', got '%s'", cfg.LogLevel)
	}
	if cfg.DryRun != false {
		t.Errorf("Expected default DryRun false")
	}
	if cfg.SyncInterval != 1*time.Minute {
		t.Errorf("Expected default SyncInterval 1m, got %v", cfg.SyncInterval)
	}
	if cfg.DNSResyncInterval != time.Hour {
		t.Errorf("Expected default DNSResyncInterval 1h, got %v", cfg.DNSResyncInterval)
	}
	if cfg.MonitorProvider != "none" {
		t.Errorf("Expected default MonitorProvider 'none', got '%s'", cfg.MonitorProvider)
	}

	// Internal Pipeline Defaults
	if cfg.Internal.Provider != "none" {
		t.Errorf("Expected default Internal Provider 'none', got '%s'", cfg.Internal.Provider)
	}
	if cfg.Internal.FilterValue != "traefik" {
		t.Errorf("Expected default Internal Filter 'traefik', got '%s'", cfg.Internal.FilterValue)
	}
	if cfg.Internal.Enabled {
		t.Errorf("Expected Internal pipeline to be Disabled by default")
	}

	// External Pipeline Defaults
	if cfg.External.Provider != "none" {
		t.Errorf("Expected default External Provider 'none', got '%s'", cfg.External.Provider)
	}
	if cfg.External.Enabled {
		t.Errorf("Expected External pipeline to be Disabled by default")
	}
}

func TestLoad_Overrides(t *testing.T) {
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("DRY_RUN", "TRUE") // Test case-insensitivity
	t.Setenv("SYNC_INTERVAL", "5m")
	t.Setenv("MONITOR_PROVIDER", "kuma")

	t.Setenv("INTERNAL_PROVIDER", "custom")
	t.Setenv("INTERNAL_CLEANUP", "true")

	t.Setenv("EXTERNAL_PROVIDER", "cloudflare")
	t.Setenv("EXTERNAL_FILTER", "public")

	cfg := Load()

	if cfg.LogLevel != "debug" {
		t.Errorf("Expected LogLevel 'debug', got '%s'", cfg.LogLevel)
	}
	if !cfg.DryRun {
		t.Errorf("Expected DryRun true")
	}
	if cfg.SyncInterval != 5*time.Minute {
		t.Errorf("Expected SyncInterval 5m, got %v", cfg.SyncInterval)
	}
	if cfg.MonitorProvider != "kuma" {
		t.Errorf("Expected MonitorProvider 'kuma', got '%s'", cfg.MonitorProvider)
	}

	if cfg.Internal.Provider != "custom" {
		t.Errorf("Expected Internal Provider 'custom', got '%s'", cfg.Internal.Provider)
	}
	if !cfg.Internal.Cleanup {
		t.Errorf("Expected Internal Cleanup true")
	}

	if cfg.External.Provider != "cloudflare" {
		t.Errorf("Expected External Provider 'cloudflare', got '%s'", cfg.External.Provider)
	}
	if cfg.External.FilterValue != "public" {
		t.Errorf("Expected External Filter 'public', got '%s'", cfg.External.FilterValue)
	}
	if !cfg.External.Enabled {
		t.Errorf("Expected External pipeline to be Enabled")
	}
}

func TestParseDuration_InvalidFallback(t *testing.T) {
	// If the user types garbage into the SYNC_INTERVAL, it should fall back to 1 minute safely
	t.Setenv("SYNC_INTERVAL", "not-a-real-time")

	cfg := Load()

	if cfg.SyncInterval != 1*time.Minute {
		t.Errorf("Expected fallback 1m for invalid duration, got %v", cfg.SyncInterval)
	}
}

func TestLoad_DNSResyncInterval(t *testing.T) {
	for raw, want := range map[string]time.Duration{
		"30m": 30 * time.Minute,
		"0":   0, // disabled
		"-5m": time.Hour,
		"bad": time.Hour,
	} {
		t.Setenv("DNS_RESYNC_INTERVAL", raw)
		if got := Load().DNSResyncInterval; got != want {
			t.Errorf("DNS_RESYNC_INTERVAL=%q: got %v, want %v", raw, got, want)
		}
	}
}

func TestLoad_KubernetesDefaults(t *testing.T) {
	t.Setenv("WATCHER", "Kubernetes")
	t.Setenv("EXTERNAL_FILTER_LABEL", "")
	t.Setenv("EXTERNAL_FILTER", "")

	cfg := Load()

	if cfg.Watcher != "kubernetes" {
		t.Errorf("Expected Watcher 'kubernetes', got '%s'", cfg.Watcher)
	}
	if cfg.External.FilterLabel != "mesh.dns.external" || cfg.External.FilterValue != "true" {
		t.Errorf("Unexpected Kubernetes external filter: %s=%s", cfg.External.FilterLabel, cfg.External.FilterValue)
	}

	t.Setenv("EXTERNAL_FILTER_LABEL", "traefik.http.routers.*.entrypoints")
	t.Setenv("EXTERNAL_FILTER", "public")
	if cfg := Load(); cfg.External.FilterLabel != "traefik.http.routers.*.entrypoints" || cfg.External.FilterValue != "public" {
		t.Errorf("Explicit filter must override Kubernetes defaults, got %s=%s", cfg.External.FilterLabel, cfg.External.FilterValue)
	}
}

func TestParseDuration(t *testing.T) {
	fallback := time.Minute
	tests := []struct {
		raw  string
		want time.Duration
	}{
		{"30s", 30 * time.Second},
		{"5m", 5 * time.Minute},
		{"1h30m", 90 * time.Minute},
		{"1ns", time.Nanosecond},
		{"", fallback},
		{"garbage", fallback},
		{"30", fallback}, // no unit
		{"0", fallback},  // a zero ticker panics
		{"0s", fallback},
		{"-1m", fallback}, // a negative ticker panics
	}
	for _, tc := range tests {
		if got := parseDuration(tc.raw, fallback); got != tc.want {
			t.Errorf("parseDuration(%q) = %v, want %v", tc.raw, got, tc.want)
		}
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
		{"none disables a pipeline", map[string]string{"INTERNAL_PROVIDER": "none", "EXTERNAL_PROVIDER": "NONE"}, func(t *testing.T, c *Config) {
			if c.Internal.Enabled || c.External.Enabled {
				t.Errorf("enabled = %v %v, want both false", c.Internal.Enabled, c.External.Enabled)
			}
		}},
		{"cleanup flags are case-insensitive and default off", map[string]string{"INTERNAL_CLEANUP": "TRUE", "EXTERNAL_CLEANUP": "yes"}, func(t *testing.T, c *Config) {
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
		{"an unreadable CLEANUP_FORCE keeps the brake", map[string]string{"CLEANUP_FORCE": "yes"}, func(t *testing.T, c *Config) {
			if c.CleanupForce {
				t.Error("CLEANUP_FORCE=yes must not skip the brake")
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
		{"log level is passed through", map[string]string{"LOG_LEVEL": "DEBUG"}, func(t *testing.T, c *Config) {
			if c.LogLevel != "DEBUG" {
				t.Errorf("log level = %q", c.LogLevel)
			}
		}},
	}
	keys := []string{"LOG_LEVEL", "DRY_RUN", "CLEANUP_FORCE", "WATCHER", "MONITOR_PROVIDER", "INTERNAL_PROVIDER", "INTERNAL_FILTER_LABEL",
		"INTERNAL_FILTER", "INTERNAL_CLEANUP", "EXTERNAL_PROVIDER", "EXTERNAL_FILTER_LABEL", "EXTERNAL_FILTER", "EXTERNAL_CLEANUP"}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range keys {
				t.Setenv(k, tc.env[k])
			}
			tc.check(t, Load())
		})
	}
}
