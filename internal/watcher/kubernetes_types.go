package watcher

import (
	"slices"
	"strconv"
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/traefik"
)

const entryPointsAnnotation = "traefik.ingress.kubernetes.io/router.entrypoints"

type objectMeta struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	Annotations map[string]string `json:"annotations"`
}

// ingressList is the subset of a networking.k8s.io/v1 IngressList we read.
type ingressList struct {
	Items []struct {
		Metadata objectMeta `json:"metadata"`
		Spec     struct {
			Rules []struct {
				Host string `json:"host"`
			} `json:"rules"`
		} `json:"spec"`
	} `json:"items"`
}

// ingressRouteList is the subset of a traefik.io/v1alpha1 IngressRouteList we read.
type ingressRouteList struct {
	Items []struct {
		Metadata objectMeta `json:"metadata"`
		Spec     struct {
			EntryPoints []string `json:"entryPoints"`
			Routes      []struct {
				Match string `json:"match"`
			} `json:"routes"`
		} `json:"spec"`
	} `json:"items"`
}

// services maps each Ingress to one router named "<ns>-<name>".
func (l ingressList) services() []core.Service {
	var out []core.Service
	for _, it := range l.Items {
		r := core.Router{
			Name:        routerName(it.Metadata, 0, 1),
			EntryPoints: traefik.SplitList(it.Metadata.Annotations[entryPointsAnnotation]),
		}
		for _, rule := range it.Spec.Rules {
			r.Hosts = append(r.Hosts, rule.Host)
		}
		if svc, ok := newService(it.Metadata, []core.Router{r}); ok {
			out = append(out, svc)
		}
	}
	return out
}

// services maps each IngressRoute route to a router ("<ns>-<name>", "-<i>" suffix when several).
func (l ingressRouteList) services() []core.Service {
	var out []core.Service
	for _, it := range l.Items {
		var routers []core.Router
		for i, route := range it.Spec.Routes {
			hosts, paths := traefik.ParseRule(route.Match)
			routers = append(routers, core.Router{
				Name:        routerName(it.Metadata, i, len(it.Spec.Routes)),
				Hosts:       hosts,
				Paths:       paths,
				EntryPoints: it.Spec.EntryPoints,
			})
		}
		if svc, ok := newService(it.Metadata, routers); ok {
			out = append(out, svc)
		}
	}
	return out
}

// newService keeps routers with at least one concrete host (wildcards and empty hosts
// can't become DNS records) and passes "mesh.*" annotations through as labels.
func newService(meta objectMeta, routers []core.Router) (core.Service, bool) {
	svc := core.Service{Name: meta.Namespace + "/" + meta.Name, Labels: map[string]string{}}
	for k, v := range meta.Annotations {
		if strings.HasPrefix(k, "mesh.") {
			svc.Labels[k] = v
		}
	}
	for _, r := range routers {
		var hosts []string
		for _, h := range r.Hosts {
			if h != "" && !strings.HasPrefix(h, "*") && !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			continue
		}
		r.Hosts = hosts
		svc.Routers = append(svc.Routers, r)
		for _, h := range hosts {
			if !slices.Contains(svc.Hosts, h) {
				svc.Hosts = append(svc.Hosts, h)
			}
		}
	}
	return svc, len(svc.Routers) > 0
}

// routerName builds a label-safe router name: dots would break "traefik.http.routers.*" patterns.
func routerName(meta objectMeta, i, n int) string {
	name := meta.Namespace + "-" + meta.Name
	if n > 1 {
		name += "-" + strconv.Itoa(i)
	}
	return strings.ReplaceAll(name, ".", "-")
}
