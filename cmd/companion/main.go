package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/dns/cloudflare"
	"github.com/wolf-361/traefik-mesh-companion/internal/dns/netbird"
	"github.com/wolf-361/traefik-mesh-companion/internal/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/monitor/gatus"
	"github.com/wolf-361/traefik-mesh-companion/internal/monitor/kuma"
	"github.com/wolf-361/traefik-mesh-companion/internal/server"
	"github.com/wolf-361/traefik-mesh-companion/internal/watcher"
)

// Version is injected during the Docker build process via ldflags
var Version = "dev"

// setupLogger translates the string config into a global slog instance.
func setupLogger(level string) {
	var slogLevel slog.Level
	switch strings.ToLower(level) {
	case "debug":
		slogLevel = slog.LevelDebug
	case "warn", "warning":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{
		Level: slogLevel,
	}

	handler := slog.NewTextHandler(os.Stdout, opts)
	slog.SetDefault(slog.New(handler))
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], server.Port)
	stop()
	os.Exit(code)
}

// run is the whole program and returns its exit code. Cancelling ctx shuts it down gracefully.
func run(ctx context.Context, args []string, healthAddr string) int {
	// --- CLI Flags & Health Check ---
	flags := flag.NewFlagSet("companion", flag.ContinueOnError)
	isHealthCheck := flags.Bool("health", false, "Run health check against the companion")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	if *isHealthCheck {
		if err := server.Check(server.CheckURL(healthAddr)); err != nil {
			fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
			return 1
		}
		return 0
	}

	// --- Global Setup ---
	cfg := config.Load()
	setupLogger(cfg.LogLevel)

	slog.Info("Starting Traefik Mesh Companion", "version", Version, "watcher", cfg.Watcher, "log_level", cfg.LogLevel)

	if cfg.DryRun {
		slog.Warn("DRY RUN MODE ENABLED. No remote state will be altered.")
	}

	// --- Watcher Initialization ---
	// Validated before any provider starts, so a typo fails fast without side effects.
	src, err := newSource(cfg.Watcher)
	if err != nil {
		slog.Error("Failed to initialize watcher", "watcher", cfg.Watcher, "error", err)
		return 1
	}

	processors, err := buildProcessors(cfg, core.NewExecutor(cfg.DryRun))
	if err != nil {
		slog.Error("Failed to initialize processors", "error", err)
		return 1
	}
	if len(processors) == 0 {
		slog.Error("No processors enabled or configured correctly. Please check your environment variables.")
		return 1
	}

	// --- Watcher & Health ---
	// The watcher flips isHealthy whenever the discovery source (Docker socket or API server) is unreachable.
	isHealthy := &atomic.Bool{}
	isHealthy.Store(true) // Assume healthy on boot
	w := watcher.New(src, cfg.SyncInterval, processors, isHealthy)
	healthServer := server.NewServer(healthAddr, slog.Default(), Version, isHealthy)

	go func() {
		if err := healthServer.Start(); err != nil {
			slog.Error("Health server crashed", "error", err)
		}
	}()
	watcherDone := make(chan struct{})
	go func() {
		w.Start(ctx)
		close(watcherDone)
	}()

	// --- Graceful Shutdown ---
	<-ctx.Done()
	slog.Info("Shutting down Traefik Mesh Companion safely...")

	// Mark as unhealthy the second we receive the shutdown signal
	isHealthy.Store(false)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := healthServer.Stop(shutdownCtx); err != nil {
		slog.Error("Failed to stop health server cleanly", "error", err)
	}

	// Let an in-flight sync finish, so exiting does not cut a provider write in half.
	select {
	case <-watcherDone:
	case <-shutdownCtx.Done():
		slog.Warn("In-flight sync still running at the shutdown timeout, exiting anyway")
	}
	return 0
}

// newSource returns the discovery source selected by WATCHER.
func newSource(name string) (watcher.Source, error) {
	switch name {
	case "docker":
		return watcher.NewDocker()
	case "kubernetes":
		return watcher.NewKubernetes()
	default:
		return nil, fmt.Errorf("unknown WATCHER %q (expected docker or kubernetes)", name)
	}
}

// buildProcessors assembles the DNS pipelines and the monitor. A selected DNS provider whose
// settings are missing, or that cannot initialize, is an error; a monitor with missing settings
// is skipped.
func buildProcessors(cfg *config.Config, exec *core.Executor) ([]core.Processor, error) {
	var processors []core.Processor

	// Internal Pipeline (DNS)
	if cfg.Internal.Enabled {
		switch cfg.Internal.Provider {
		case "netbird":
			slog.Debug("Booting NetBird Provider (Internal)...")
			nb := netbird.New(&cfg.Internal, exec, cfg.DNSResyncInterval, cfg.CleanupForce)
			if nb == nil {
				return nil, errors.New("netbird: NETBIRD_API_TOKEN and NETBIRD_TARGET_IP must both be set")
			}
			if err := nb.Init(); err != nil {
				return nil, fmt.Errorf("netbird: %w", err)
			}
			processors = append(processors, nb)
		default:
			slog.Warn("Unknown internal provider requested", "provider", cfg.Internal.Provider)
		}
	}

	// External Pipeline (DNS)
	if cfg.External.Enabled {
		switch cfg.External.Provider {
		case "cloudflare":
			slog.Debug("Booting Cloudflare Provider (External)...")
			cf := cloudflare.New(&cfg.External, exec, cfg.DNSResyncInterval, cfg.CleanupForce)
			if cf == nil {
				return nil, errors.New("cloudflare: CLOUDFLARE_API_TOKEN and CLOUDFLARE_TARGET_DOMAIN must both be set")
			}
			if err := cf.Init(); err != nil {
				return nil, fmt.Errorf("cloudflare: %w", err)
			}
			processors = append(processors, cf)
		default:
			slog.Warn("Unknown external provider requested", "provider", cfg.External.Provider)
		}
	}

	// Monitoring. New returns a nil *Client when its settings are missing; checking before the
	// interface assignment keeps a typed nil out of monitorClient.
	var monitorClient monitor.Provider
	switch cfg.MonitorProvider {
	case "gatus":
		slog.Debug("Booting Gatus Provider...")
		if g := gatus.New(exec, cfg.CleanupForce); g != nil {
			monitorClient = g
		}
	case "kuma":
		slog.Debug("Booting Uptime Kuma Provider...")
		if err := kuma.CheckConfig(); err != nil {
			return nil, fmt.Errorf("kuma: %w", err)
		}
		if k := kuma.New(exec); k != nil {
			monitorClient = k
		}
	case "none":
		slog.Debug("No monitoring provider requested.")
	default:
		slog.Warn("Unknown monitoring provider requested", "provider", cfg.MonitorProvider)
	}

	if monitorClient != nil {
		if err := monitorClient.SyncState(); err != nil {
			slog.Warn("Initial monitor sync failed, continuing anyway", "error", err, "provider", cfg.MonitorProvider)
		}
		processors = append(processors, monitorClient)
	} else if cfg.MonitorProvider == "gatus" || cfg.MonitorProvider == "kuma" {
		slog.Warn("Monitoring provider requested but not configured, skipping", "provider", cfg.MonitorProvider)
	}

	return processors, nil
}
