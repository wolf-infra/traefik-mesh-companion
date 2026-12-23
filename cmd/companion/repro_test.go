package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// EXTERNAL_PROVIDER=cloudflare (explicit opt-in, default is none) with a misspelled token var
// must say so at the default log level, like the monitor path does.
func TestReproMissingDNSCredentialsWarns(t *testing.T) {
	setEnv(t, map[string]string{
		"INTERNAL_PROVIDER": "none", "EXTERNAL_PROVIDER": "cloudflare",
		"CLOUDFLARE_TARGET_DOMAIN": "tunnel.example.net", // CLOUDFLARE_API_TOKEN misspelled -> unset
	})
	cfg := config.Load()
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	procs, err := buildProcessors(cfg, core.NewExecutor(true))
	if err != nil || len(procs) != 0 {
		t.Fatalf("procs = %v, err = %v", procs, err)
	}
	if !strings.Contains(strings.ToLower(buf.String()), "cloudflare") {
		t.Errorf("nothing logged at info+ about the skipped Cloudflare provider; log:\n%s", buf.String())
	}
}
