package monitor

import (
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// Provider ensures that any monitoring client (Gatus, Kuma, etc.)
// can sync its initial state and hook into the main event watcher.
type Provider interface {
	core.Processor
	SyncState() error
}

// Endpoint represents the generic payload we extract from Traefik labels
type Endpoint struct {
	Name  string
	URL   string
	Group string
}

// Routers returns the service routers, or a single "default" router for
// services without HTTP routes (so service-level monitors still apply).
func Routers(svc core.Service) []core.Router {
	if len(svc.Routers) == 0 {
		return []core.Router{{Name: "default"}}
	}
	return svc.Routers
}

// URL returns the URL to monitor for a router: https://<first host><first path>, falling back to
// the service's first host. An override starting with "/" is appended to that URL (and yields ""
// when there is no host); any other override replaces it.
func URL(svc core.Service, router core.Router, override string) string {
	detected := ""
	switch {
	case len(router.Hosts) > 0:
		detected = "https://" + router.Hosts[0]
		if len(router.Paths) > 0 {
			detected += router.Paths[0]
		}
	case len(svc.Hosts) > 0:
		detected = "https://" + svc.Hosts[0]
	}

	switch {
	case override == "":
		return detected
	case !strings.HasPrefix(override, "/"):
		return override
	case detected == "":
		return ""
	default:
		return strings.TrimRight(detected, "/") + override
	}
}
