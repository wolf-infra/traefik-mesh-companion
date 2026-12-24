package kuma

import (
	"strconv"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	meshmonitor "github.com/wolf-361/traefik-mesh-companion/internal/monitor"
)

// getMeshLabel handles the hierarchy: Router Override > Global Service Label
func getMeshLabel(svc core.Service, routerName string, key string) string {
	return svc.Lookup(labelRouter(routerName), "kuma."+key, key)
}

// getMeshBool is getMeshLabel for boolean labels; set is false when absent or unreadable.
func getMeshBool(svc core.Service, routerName string, key string) (value, set bool) {
	return svc.Bool(labelRouter(routerName), "kuma."+key, key)
}

// labelRouter maps the synthetic "default" router (router-less services) to service scope.
func labelRouter(routerName string) string {
	if routerName == "default" {
		return ""
	}
	return routerName
}

// statusLabels resolves the status page and tag labels of one router, keyed the way the tag
// manager and the coordinator read them (mesh.kuma.<property>), so those labels follow the
// router > service hierarchy without changing the coordinator payload.
func statusLabels(svc core.Service, routerName string) map[string]string {
	out := make(map[string]string)
	for _, key := range []string{"pages", "group", "tags"} {
		if v := getMeshLabel(svc, routerName, key); v != "" {
			out["mesh.kuma."+key] = v
		}
	}
	if hidden, ok := getMeshBool(svc, routerName, "hide_status"); ok {
		out["mesh.kuma.hide_status"] = strconv.FormatBool(hidden)
	}
	return out
}

// resolveMonitorURL returns the URL to monitor, honouring the kuma url override.
func resolveMonitorURL(svc core.Service, router core.Router) string {
	return meshmonitor.URL(svc, router, getMeshLabel(svc, router.Name, "url"))
}

// isEnabled checks if Kuma is active for this router: kuma.enable, else managed=false opts out,
// else KUMA_AUTO_ENABLE. managed=true opts nothing in.
func isEnabled(svc core.Service, routerName string, autoEnable bool) bool {
	if enabled, ok := getMeshBool(svc, routerName, "enable"); ok {
		return enabled
	}
	if managed, ok := svc.Bool(labelRouter(routerName), "managed"); ok && !managed {
		return false
	}
	return autoEnable
}
