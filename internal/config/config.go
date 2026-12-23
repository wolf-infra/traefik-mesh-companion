package config

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Load reads the core environment variables.
func Load() *Config {
	cfg := &Config{
		LogLevel:          getEnvOrDefault("LOG_LEVEL", "info"),
		DryRun:            parseDryRun(os.Getenv("DRY_RUN")),
		CleanupForce:      parseCleanupForce(os.Getenv("CLEANUP_FORCE")),
		SyncInterval:      parseDuration(os.Getenv("SYNC_INTERVAL"), 1*time.Minute),
		DNSResyncInterval: parseResync(os.Getenv("DNS_RESYNC_INTERVAL")),
		MonitorProvider:   strings.ToLower(getEnvOrDefault("MONITOR_PROVIDER", "none")),
		Watcher:           strings.ToLower(getEnvOrDefault("WATCHER", "docker")),
	}

	// Internal: every router by default (set INTERNAL_FILTER_LABEL to filter).
	// External: Docker filters on entrypoints; Kubernetes is opt-in via mesh.dns.external.
	externalLabel, externalValue := "traefik.http.routers.*.entrypoints", "https"
	if cfg.Watcher == "kubernetes" {
		externalLabel, externalValue = "mesh.dns.external", "true"
	}

	cfg.Internal = Pipeline{
		Provider:    strings.ToLower(getEnvOrDefault("INTERNAL_PROVIDER", "none")),
		FilterLabel: os.Getenv("INTERNAL_FILTER_LABEL"),
		FilterValue: getEnvOrDefault("INTERNAL_FILTER", "traefik"),
		Cleanup:     strings.ToLower(os.Getenv("INTERNAL_CLEANUP")) == "true",
	}
	cfg.Internal.Enabled = cfg.Internal.Provider != "none"

	cfg.External = Pipeline{
		Provider:    strings.ToLower(getEnvOrDefault("EXTERNAL_PROVIDER", "none")),
		FilterLabel: getEnvOrDefault("EXTERNAL_FILTER_LABEL", externalLabel),
		FilterValue: getEnvOrDefault("EXTERNAL_FILTER", externalValue),
		Cleanup:     strings.ToLower(os.Getenv("EXTERNAL_CLEANUP")) == "true",
	}
	cfg.External.Enabled = cfg.External.Provider != "none"

	// --- LOG THE FINAL CORE CONFIG ---
	slog.Debug("Core Configuration Loaded",
		"watcher", cfg.Watcher,
		"monitor_provider", cfg.MonitorProvider,
		"internal_provider", cfg.Internal.Provider,
		"external_provider", cfg.External.Provider,
		"dry_run", cfg.DryRun,
		"cleanup_force", cfg.CleanupForce,
		"sync_interval", cfg.SyncInterval,
		"dns_resync_interval", cfg.DNSResyncInterval,
	)

	return cfg
}

func getEnvOrDefault(key, fallback string) string {
	if val, exists := os.LookupEnv(key); exists && val != "" {
		return val
	}
	return fallback
}

// parseDuration returns raw as a positive duration, or fallback. Zero and negative values are
// rejected: the watcher's ticker panics on them.
func parseDuration(raw string, fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return fallback
}

// parseResync reads DNS_RESYNC_INTERVAL: a duration, 0 to disable, 1h when unset or invalid.
func parseResync(raw string) time.Duration {
	if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
		return d
	}
	return time.Hour
}

// parseDryRun accepts what strconv.ParseBool does (1, t, true, 0, f, false, ...). Anything else
// it cannot read, such as "yes", fails safe into dry run instead of quietly running live.
func parseDryRun(v string) bool {
	if v == "" {
		return false
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		slog.Warn("DRY_RUN is not a boolean, staying in dry run", "value", v)
		return true
	}
	return on
}

// parseCleanupForce reads CLEANUP_FORCE with strconv.ParseBool. A value it cannot read keeps the
// mass-deletion brake on.
func parseCleanupForce(v string) bool {
	if v == "" {
		return false
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		slog.Warn("CLEANUP_FORCE is not a boolean, keeping the mass-deletion brake", "value", v)
		return false
	}
	return on
}
