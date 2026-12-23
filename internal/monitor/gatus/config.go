package gatus

import (
	"log/slog"
	"os"
	"strconv"
)

type Config struct {
	BridgeURL  string
	APIKey     string
	AutoEnable bool
	Cleanup    bool // GATUS_CLEANUP: delete owned endpoints that are no longer discovered
	// Owner marks the endpoints this instance manages; instances sharing a bridge need distinct values.
	Owner string
}

func LoadConfig() *Config {
	url := os.Getenv("GATUS_BRIDGE_URL")
	apiKey := os.Getenv("GATUS_API_KEY")

	slog.Debug("Raw Gatus Environment Variables",
		"bridge_url", url,
		"api_key_length", len(apiKey),
		"auto_enable", os.Getenv("GATUS_AUTO_ENABLE"),
		"owner", os.Getenv("GATUS_OWNER"),
		"cleanup", os.Getenv("GATUS_CLEANUP"),
	)

	if url == "" {
		return nil
	}
	owner := os.Getenv("GATUS_OWNER")
	if owner == "" {
		owner = "traefik-mesh-companion"
	}
	return &Config{
		BridgeURL:  url,
		APIKey:     apiKey,
		AutoEnable: os.Getenv("GATUS_AUTO_ENABLE") == "true",
		Owner:      owner,
		Cleanup:    parseCleanup(os.Getenv("GATUS_CLEANUP")),
	}
}

// parseCleanup reads GATUS_CLEANUP with strconv.ParseBool. Unset keeps cleanup on; a value it
// cannot read turns it off, the side that never deletes.
func parseCleanup(v string) bool {
	if v == "" {
		return true
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		slog.Warn("GATUS_CLEANUP is not a boolean, disabling cleanup", "value", v)
		return false
	}
	return on
}
