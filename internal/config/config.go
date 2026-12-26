package config

import (
	"log/slog"
	"os"
	"strings"
	"time"
)

// Load reads the core environment variables. A value it cannot read is an error naming the
// variable, never a silent fallback to the default.
func Load() (*Config, error) {
	env := &Env{}
	cfg := &Config{
		DryRun:            parseDryRun(os.Getenv("DRY_RUN")),
		CleanupForce:      env.Bool("CLEANUP_FORCE", false),
		SyncInterval:      env.Duration("SYNC_INTERVAL", 1*time.Minute),
		DNSResyncInterval: env.Duration("DNS_RESYNC_INTERVAL", time.Hour),         // 0 disables
		DNSOwner:          getEnvOrDefault("DNS_OWNER", "traefik-mesh-companion"), // the pre-rename name: existing records carry it, so changing it would orphan them (#130)
		MonitorProvider:   strings.ToLower(getEnvOrDefault("MONITOR_PROVIDER", "none")),
		Watcher:           strings.ToLower(getEnvOrDefault("WATCHER", "docker")),
	}
	if cfg.SyncInterval == 0 { // the watcher's ticker panics on it
		env.Fail("SYNC_INTERVAL must be greater than 0")
	}

	// Internal: every router by default (set INTERNAL_FILTER_LABEL to filter).
	// External: Docker filters on entrypoints; Kubernetes is opt-in via mesh.dns.external.
	externalLabel, externalValue := "traefik.http.routers.*.entrypoints", "websecure"
	if cfg.Watcher == "kubernetes" {
		externalLabel, externalValue = "mesh.dns.external", "true"
	}

	cfg.Internal = Pipeline{
		Provider:    strings.ToLower(getEnvOrDefault("INTERNAL_PROVIDER", "none")),
		FilterLabel: os.Getenv("INTERNAL_FILTER_LABEL"),
		FilterValue: os.Getenv("INTERNAL_FILTER"),
		Cleanup:     env.Bool("INTERNAL_CLEANUP", false),
	}
	// A value without a label would be ignored, a label without a value would select every router.
	if (cfg.Internal.FilterLabel == "") != (cfg.Internal.FilterValue == "") {
		env.Fail("INTERNAL_FILTER_LABEL and INTERNAL_FILTER must be set together")
	}

	cfg.External = Pipeline{
		Provider:    strings.ToLower(getEnvOrDefault("EXTERNAL_PROVIDER", "none")),
		FilterLabel: getEnvOrDefault("EXTERNAL_FILTER_LABEL", externalLabel),
		FilterValue: getEnvOrDefault("EXTERNAL_FILTER", externalValue),
		Cleanup:     env.Bool("EXTERNAL_CLEANUP", false),
	}

	// Checked here, before any provider starts, so a typo fails without side effects.
	env.OneOf("INTERNAL_PROVIDER", cfg.Internal.Provider, "netbird", "none")
	env.OneOf("EXTERNAL_PROVIDER", cfg.External.Provider, "cloudflare", "none")
	env.OneOf("MONITOR_PROVIDER", cfg.MonitorProvider, "kuma", "gatus", "none")

	if err := env.Err(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func getEnvOrDefault(key, fallback string) string {
	if val, exists := os.LookupEnv(key); exists && val != "" {
		return val
	}
	return fallback
}

// parseDryRun reads DRY_RUN with ParseBool. Unlike every other boolean, a value it cannot read
// (such as "yes") does not stop startup: it fails safe into dry run instead of running live.
func parseDryRun(v string) bool {
	if v == "" {
		return false
	}
	on, err := ParseBool(v)
	if err != nil {
		slog.Warn("DRY_RUN is not a boolean, staying in dry run", "value", v)
		return true
	}
	return on
}
