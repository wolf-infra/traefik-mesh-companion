package monitor

import "github.com/wolf-361/traefik-mesh-companion/internal/core"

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
