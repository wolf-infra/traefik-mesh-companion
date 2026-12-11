package kuma

import (
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// getMeshLabel handles the hierarchy: Router Override > Global Service Label
func getMeshLabel(svc core.Service, routerName string, key string) string {
	if routerName == "default" {
		routerName = ""
	}
	return svc.Lookup(routerName, "kuma."+key, key)
}

// resolveMonitorURL purely handles AST parsing and relative/absolute overrides
func resolveMonitorURL(svc core.Service, router core.Router) string {
	basePath := ""
	if len(router.Paths) > 0 {
		basePath = router.Paths[0]
	}

	detectedURL := ""
	if len(router.Hosts) > 0 {
		detectedURL = "https://" + router.Hosts[0] + basePath
	} else if len(svc.Hosts) > 0 {
		detectedURL = "https://" + svc.Hosts[0]
	}

	if urlOverride := getMeshLabel(svc, router.Name, "url"); urlOverride != "" {
		if strings.HasPrefix(urlOverride, "/") {
			return strings.TrimRight(detectedURL, "/") + urlOverride
		}
		return urlOverride
	}
	return detectedURL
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
