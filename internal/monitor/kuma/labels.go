package kuma

import (
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	meshmonitor "github.com/wolf-361/traefik-mesh-companion/internal/monitor"
)

// getMeshLabel handles the hierarchy: Router Override > Global Service Label
func getMeshLabel(svc core.Service, routerName string, key string) string {
	if routerName == "default" {
		routerName = ""
	}
	return svc.Lookup(routerName, "kuma."+key, key)
}

// resolveMonitorURL returns the URL to monitor, honouring the kuma url override.
func resolveMonitorURL(svc core.Service, router core.Router) string {
	return meshmonitor.URL(svc, router, getMeshLabel(svc, router.Name, "url"))
}

// isEnabled checks if Kuma is active for this router
func isEnabled(svc core.Service, routerName string, autoEnable bool) bool {
	if val := getMeshLabel(svc, routerName, "enable"); val != "" {
		return strings.ToLower(val) == "true"
	}
	if val := getMeshLabel(svc, routerName, "managed"); val != "" {
		return strings.ToLower(val) == "true"
	}
	return autoEnable
}
