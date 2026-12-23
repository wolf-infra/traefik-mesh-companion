package config

import "time"

// Pipeline defines how to filter Traefik labels for a specific sync path.
type Pipeline struct {
	Provider    string
	FilterLabel string
	FilterValue string
	Cleanup     bool
}

// Filter describes the router filter for the startup summary.
func (p Pipeline) Filter() string {
	if p.FilterLabel == "" {
		return "every router"
	}
	return p.FilterLabel + "=" + p.FilterValue
}

// Config holds ONLY the universal application settings.
type Config struct {
	DryRun       bool
	CleanupForce bool // skip the mass-deletion brake (not the grace period)

	SyncInterval      time.Duration
	DNSResyncInterval time.Duration // 0 disables the periodic DNS resync
	DNSOwner          string        // marks the DNS records this instance manages
	Watcher           string        // "docker" or "kubernetes"

	Internal        Pipeline
	External        Pipeline
	MonitorProvider string
}
