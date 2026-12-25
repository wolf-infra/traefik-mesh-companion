package cloudflare

import (
	"errors"
	"os"
)

// Config holds settings required specifically for Cloudflare.
type Config struct {
	Token  string
	Target string
}

// LoadConfig fetches Cloudflare variables and fails when one is missing.
func LoadConfig() (*Config, error) {
	token := os.Getenv("CLOUDFLARE_API_TOKEN")
	target := os.Getenv("CLOUDFLARE_TARGET_DOMAIN")

	if token == "" || target == "" {
		return nil, errors.New("CLOUDFLARE_API_TOKEN and CLOUDFLARE_TARGET_DOMAIN must both be set")
	}

	return &Config{
		Token:  token,
		Target: target,
	}, nil
}
