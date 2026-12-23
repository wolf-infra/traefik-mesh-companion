package kuma

import (
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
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

// LoadConfig fetches Kuma variables. Returns nil if core requirements are missing.
func LoadConfig() *Config {
	url := os.Getenv("KUMA_URL")
	username := os.Getenv("KUMA_USERNAME")
	password := os.Getenv("KUMA_PASSWORD")

	slog.Debug("Raw Kuma Environment Variables",
		"url", url,
		"username", username,
		"password_length", len(password),
	)

	if url == "" || username == "" || password == "" {
		return nil
	}

	return &Config{
		URL:        url,
		Username:   username,
		Password:   password,
		AutoEnable: os.Getenv("KUMA_AUTO_ENABLE") == "true",
		Autosetup:  os.Getenv("KUMA_AUTOSETUP") == "true",

		CoordinatorMode:  strings.ToLower(getEnvString("KUMA_COORDINATOR_MODE", "client")),
		CoordinatorURL:   getEnvString("KUMA_COORDINATOR_URL", ""),
		CoordinatorPort:  getEnvString("KUMA_COORDINATOR_PORT", "8080"),
		CoordinatorToken: os.Getenv("KUMA_COORDINATOR_TOKEN"),

		GlobalStatusPageSlug:   getEnvString("KUMA_GLOBAL_STATUS_PAGE", "none"),
		GlobalStatusPageDomain: getEnvString("KUMA_GLOBAL_STATUS_PAGE_DOMAIN", ""),

		DefaultTags: getEnvStringSlice("KUMA_DEFAULT_TAGS", []string{}),

		DefaultInterval:      getEnvInt64("KUMA_DEFAULT_INTERVAL", 60),
		DefaultMaxRetries:    getEnvInt64("KUMA_DEFAULT_MAX_RETRIES", 3),
		DefaultRetryInterval: getEnvInt64("KUMA_DEFAULT_RETRY_INTERVAL", 60),
		DefaultMaxRedirects:  getEnvInt("KUMA_DEFAULT_MAX_REDIRECTS", 0),
		DefaultAcceptedStatusCodes: getEnvStringSlice("KUMA_DEFAULT_ACCEPTED_STATUS_CODES",
			[]string{"200-299"}),
	}
}

// CheckConfig fails on Kuma settings that would otherwise be ignored or unsafe: KUMA_AUTOSETUP
// without the username and password the setup creates the first user from (LoadConfig alone
// would just skip Kuma), and a coordinator server or remote client without the shared token
// that keeps other hosts from driving the status pages.
func CheckConfig() error {
	if os.Getenv("KUMA_AUTOSETUP") == "true" && (os.Getenv("KUMA_USERNAME") == "" || os.Getenv("KUMA_PASSWORD") == "") {
		return errors.New("KUMA_AUTOSETUP needs KUMA_USERNAME and KUMA_PASSWORD")
	}
	remote := strings.ToLower(os.Getenv("KUMA_COORDINATOR_MODE")) == "server" || os.Getenv("KUMA_COORDINATOR_URL") != ""
	if remote && os.Getenv("KUMA_COORDINATOR_TOKEN") == "" {
		return errors.New("a coordinator server or client (KUMA_COORDINATOR_MODE=server or KUMA_COORDINATOR_URL) needs KUMA_COORDINATOR_TOKEN")
	}
	return nil
}

func getEnvString(key string, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func getEnvInt64(key string, fallback int64) int64 {
	if val, err := strconv.ParseInt(os.Getenv(key), 10, 64); err == nil {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if val, err := strconv.Atoi(os.Getenv(key)); err == nil {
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
