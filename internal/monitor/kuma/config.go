package kuma

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
)

// Config holds settings required specifically for Uptime Kuma.
type Config struct {
	URL        string
	Username   string
	Password   string
	AutoEnable bool
	Autosetup  bool // create the first user on a fresh Kuma from Username and Password

	// Coordinator
	CoordinatorMode  string // "server" or "client" (the default)
	CoordinatorURL   string
	CoordinatorPort  string
	CoordinatorToken string // shared secret between the server and its clients

	// Status Page Configuration
	GlobalStatusPageSlug   string
	GlobalStatusPageDomain string

	DefaultTags []string

	// Global Defaults
	DefaultInterval            int64
	DefaultMaxRetries          int64
	DefaultRetryInterval       int64
	DefaultAcceptedStatusCodes []string
	DefaultMaxRedirects        int
}

// LoadConfig fetches Kuma variables. It fails when the credentials are missing, when a value
// cannot be read, and when a coordinator server or remote client has no KUMA_COORDINATOR_TOKEN,
// the shared secret that keeps other hosts from driving the status pages.
func LoadConfig() (*Config, error) {
	url := os.Getenv("KUMA_URL")
	username := os.Getenv("KUMA_USERNAME")
	password := os.Getenv("KUMA_PASSWORD")
	if url == "" || username == "" || password == "" {
		return nil, errors.New("KUMA_URL, KUMA_USERNAME and KUMA_PASSWORD must all be set")
	}

	env := &config.Env{}
	cfg := &Config{
		URL:        url,
		Username:   username,
		Password:   password,
		AutoEnable: env.Bool("KUMA_AUTO_ENABLE", false),
		Autosetup:  env.Bool("KUMA_AUTOSETUP", false),

		CoordinatorMode:  strings.ToLower(getEnvString("KUMA_COORDINATOR_MODE", "client")),
		CoordinatorURL:   getEnvString("KUMA_COORDINATOR_URL", ""),
		CoordinatorPort:  getEnvString("KUMA_COORDINATOR_PORT", "8080"),
		CoordinatorToken: os.Getenv("KUMA_COORDINATOR_TOKEN"),

		GlobalStatusPageSlug:   getEnvString("KUMA_GLOBAL_STATUS_PAGE", "none"),
		GlobalStatusPageDomain: getEnvString("KUMA_GLOBAL_STATUS_PAGE_DOMAIN", ""),

		DefaultTags: getEnvStringSlice("KUMA_DEFAULT_TAGS", []string{}),

		DefaultInterval:      int64(env.Int("KUMA_DEFAULT_INTERVAL", 60, 1)),
		DefaultMaxRetries:    int64(env.Int("KUMA_DEFAULT_MAX_RETRIES", 3, 0)),
		DefaultRetryInterval: int64(env.Int("KUMA_DEFAULT_RETRY_INTERVAL", 60, 1)),
		DefaultMaxRedirects:  env.Int("KUMA_DEFAULT_MAX_REDIRECTS", 0, 0),
		DefaultAcceptedStatusCodes: getEnvStringSlice("KUMA_DEFAULT_ACCEPTED_STATUS_CODES",
			[]string{"200-299"}),
	}

	env.OneOf("KUMA_COORDINATOR_MODE", cfg.CoordinatorMode, "server", "client")
	if port, err := strconv.Atoi(cfg.CoordinatorPort); err != nil || port < 1 || port > 65535 {
		env.Fail("KUMA_COORDINATOR_PORT=%q is not a port (expected 1-65535)", cfg.CoordinatorPort)
	}
	if cfg.coordinatorRole() != "local" && cfg.CoordinatorToken == "" {
		env.Fail("a coordinator server or client (KUMA_COORDINATOR_MODE=server or KUMA_COORDINATOR_URL) needs KUMA_COORDINATOR_TOKEN")
	}
	if err := env.Err(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// coordinatorRole names who handles status pages: this instance for others (server), another
// instance (client), or this instance alone (local).
func (c *Config) coordinatorRole() string {
	switch {
	case c.CoordinatorMode == "server":
		return "server"
	case c.CoordinatorURL != "":
		return "client"
	default:
		return "local"
	}
}

func getEnvString(key string, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func getEnvStringSlice(key string, fallback []string) []string {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	var parts []string
	for _, p := range strings.Split(val, ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return fallback
	}
	return parts
}
