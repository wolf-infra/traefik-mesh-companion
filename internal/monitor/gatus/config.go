package gatus

import (
	"log/slog"
	"os"
)

type Config struct {
	BridgeURL  string
	APIKey     string
	AutoEnable bool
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
	}
}
