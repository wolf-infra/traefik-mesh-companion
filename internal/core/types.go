package core

import (
	"fmt"
	"log/slog"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
)

// Router is one routing rule discovered by a watcher (a Traefik router label set,
// an Ingress, or an IngressRoute route), already parsed.
type Router struct {
	Name        string
	Hosts       []string
	Paths       []string
	EntryPoints []string
}

// Service represents a normalized Traefik application discovered by a watcher.
type Service struct {
	Name    string            // Docker: container name. Kubernetes: "<namespace>/<name>"
	Hosts   []string          // Union of all router hosts (fallback for host-less routers)
	Labels  map[string]string // Docker labels, or Kubernetes "mesh.*" annotations
	Routers []Router
}

// Lookup resolves a mesh setting following the label hierarchy:
// router scope first (mesh.routers.<router>.<key>, then the legacy
// traefik.http.routers.<router>.mesh.<key>), then service scope (mesh.<key>).
// With several keys, each scope tries them in order. Empty router skips router scope.
func (s Service) Lookup(router string, keys ...string) string {
	_, v := s.lookup(router, keys)
	return v
}

// lookup is Lookup that also returns the label it read ("" when none matched).
func (s Service) lookup(router string, keys []string) (label, value string) {
	if router != "" {
		for _, k := range keys {
			for _, l := range []string{
				fmt.Sprintf("mesh.routers.%s.%s", router, k),
				fmt.Sprintf("traefik.http.routers.%s.mesh.%s", router, k),
			} {
				if v, ok := s.Labels[l]; ok {
					return l, v
				}
			}
		}
	}
	for _, k := range keys {
		if v, ok := s.Labels["mesh."+k]; ok {
			return "mesh." + k, v
		}
	}
	return "", ""
}

// Bool resolves a boolean label like Lookup, parsed like boolean settings (config.ParseBool:
// true/false, 1/0, t/f, any case). set is false when the label is absent, empty or unreadable;
// an unreadable value is logged so the caller's default applies visibly.
func (s Service) Bool(router string, keys ...string) (value, set bool) {
	label, raw := s.lookup(router, keys)
	if raw == "" {
		return false, false
	}
	b, err := config.ParseBool(raw)
	if err != nil {
		slog.Warn("Ignoring label: not a boolean (expected true/false, 1/0 or t/f)",
			"service", s.Name, "router", router, "label", label, "value", raw)
		return false, false
	}
	return b, true
}

// Processor is the interface all integrations (NetBird, Kuma) must implement
type Processor interface {
	Name() string
	Process(services []Service) error
}
