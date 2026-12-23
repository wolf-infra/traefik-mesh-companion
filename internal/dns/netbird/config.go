package netbird

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

// Config holds settings required specifically for NetBird.
type Config struct {
	Token  string
	APIURL string
	Target string
}

// LoadConfig fetches NetBird variables and fails when one is missing or invalid.
func LoadConfig() (*Config, error) {
	token := os.Getenv("NETBIRD_API_TOKEN")
	target := os.Getenv("NETBIRD_TARGET_IP")
	customURL := os.Getenv("NETBIRD_API_URL")

	if token == "" || target == "" {
		return nil, errors.New("NETBIRD_API_TOKEN and NETBIRD_TARGET_IP must both be set")
	}
	// NetBird only gets A records.
	ip := net.ParseIP(target).To4()
	if ip == nil || strings.Contains(target, ":") {
		return nil, fmt.Errorf("NETBIRD_TARGET_IP=%q is not an IPv4 address", target)
	}

	apiURL := "https://api.netbird.io/api"
	if customURL != "" {
		apiURL = customURL
	}

	return &Config{
		Token:  token,
		APIURL: strings.TrimRight(apiURL, "/"),
		Target: target,
	}, nil
}
