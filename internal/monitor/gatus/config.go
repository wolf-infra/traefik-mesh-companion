package gatus

import (
	"errors"
	"os"

	"github.com/studiodrave/meshpost/internal/config"
)

type Config struct {
	BridgeURL  string
	APIKey     string
	AutoEnable bool
	Cleanup    bool // GATUS_CLEANUP: delete owned endpoints that are no longer discovered
	// Owner marks the endpoints this instance manages; instances sharing a bridge need distinct values.
	Owner string
}

// LoadConfig fetches Gatus variables and fails when one is missing or unreadable.
func LoadConfig() (*Config, error) {
	url := os.Getenv("GATUS_BRIDGE_URL")
	if url == "" {
		return nil, errors.New("GATUS_BRIDGE_URL must be set")
	}
	env := &config.Env{}
	autoEnable := env.Bool("GATUS_AUTO_ENABLE", false)
	cleanup := env.Bool("GATUS_CLEANUP", true)
	if err := env.Err(); err != nil {
		return nil, err
	}
	owner := os.Getenv("GATUS_OWNER")
	if owner == "" {
		owner = "traefik-mesh-companion" // the pre-rename name: existing endpoints carry it, so changing it would orphan them (#130)
	}
	return &Config{
		BridgeURL:  url,
		APIKey:     os.Getenv("GATUS_API_KEY"),
		AutoEnable: autoEnable,
		Owner:      owner,
		Cleanup:    cleanup,
	}, nil
}
