package main

import (
	"cmp"
	"context"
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

// setupLogger installs the global slog instance at LOG_LEVEL. An unknown level is an error; the
// logger is then left at info so the error can still be reported.
func setupLogger(level string) error {
	var slogLevel slog.Level
	var err error
	switch strings.ToLower(level) {
	case "debug":
		slogLevel = slog.LevelDebug
	case "", "info":
		slogLevel = slog.LevelInfo
	case "warn", "warning":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
		err = fmt.Errorf("unknown LOG_LEVEL %q (expected debug, info, warn or error)", level)
	}

	opts := &slog.HandlerOptions{
		Level: slogLevel,
	}

	handler := slog.NewTextHandler(os.Stdout, opts)
	slog.SetDefault(slog.New(handler))
	return err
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
	// The logger comes first, so everything config loading logs uses its level and format.
	logLevel := os.Getenv("LOG_LEVEL")
	if err := setupLogger(logLevel); err != nil {
		slog.Error("Invalid configuration", "error", err)
		return 1
	}
	cfg, err := config.Load()
	if err != nil {
		slog.Error("Invalid configuration", "error", err)
		return 1
	}

	slog.Info("Starting Traefik Mesh Companion", "version", Version, "watcher", cfg.Watcher,
		"log_level", cmp.Or(logLevel, "info"), "dry_run", cfg.DryRun, "sync_interval", cfg.SyncInterval,
		"dns_resync_interval", cfg.DNSResyncInterval)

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
		slog.Error("Nothing to do: set at least one of INTERNAL_PROVIDER, EXTERNAL_PROVIDER or MONITOR_PROVIDER")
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

// buildProcessors assembles the DNS pipelines and the monitor. config.Load has already rejected
// unknown provider names; a selected provider whose settings are missing or invalid, or a DNS
// provider that cannot initialize, is an error.
func buildProcessors(cfg *config.Config, exec *core.Executor) ([]core.Processor, error) {
	var processors []core.Processor

	if cfg.Internal.Provider == "netbird" {
		nb, err := netbird.New(&cfg.Internal, exec, cfg.DNSResyncInterval, cfg.CleanupForce)
		if err == nil {
			err = nb.Init()
		}
		if err != nil {
			return nil, fmt.Errorf("netbird: %w", err)
		}
		processors = append(processors, nb)
	}

	if cfg.External.Provider == "cloudflare" {
		cf, err := cloudflare.New(&cfg.External, exec, cfg.DNSResyncInterval, cfg.DNSOwner, cfg.CleanupForce)
		if err == nil {
			err = cf.Init()
		}
		if err != nil {
			return nil, fmt.Errorf("cloudflare: %w", err)
		}
		processors = append(processors, cf)
	}

	// Assigned only on success, so a typed nil never ends up in monitorClient.
	var monitorClient monitor.Provider
	switch cfg.MonitorProvider {
	case "gatus":
		g, err := gatus.New(exec, cfg.CleanupForce)
		if err != nil {
			return nil, fmt.Errorf("gatus: %w", err)
		}
		monitorClient = g
	case "kuma":
		k, err := kuma.New(exec)
		if err != nil {
			return nil, fmt.Errorf("kuma: %w", err)
		}
		monitorClient = k
	}

	if monitorClient != nil {
		if err := monitorClient.SyncState(); err != nil {
			slog.Warn("Initial monitor sync failed, continuing anyway", "error", err, "provider", cfg.MonitorProvider)
		}
		processors = append(processors, monitorClient)
	}

	return processors, nil
}
