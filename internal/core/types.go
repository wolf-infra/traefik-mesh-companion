package core

import "fmt"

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
	if router != "" {
		for _, k := range keys {
			if v, ok := s.Labels[fmt.Sprintf("mesh.routers.%s.%s", router, k)]; ok {
				return v
			}
			if v, ok := s.Labels[fmt.Sprintf("traefik.http.routers.%s.mesh.%s", router, k)]; ok {
				return v
			}
		}
	}
	for _, k := range keys {
		if v, ok := s.Labels["mesh."+k]; ok {
			return v
		}
	}
	return ""
}

// Processor is the interface all integrations (NetBird, Kuma) must implement
type Processor interface {
	Name() string
	Process(services []Service) error
}
