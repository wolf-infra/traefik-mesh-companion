package traefik

import (
	"slices"
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const routerPrefix = "traefik.http.routers."

// ServiceFromLabels translates Traefik Docker labels into a normalized Service:
// one Router per traefik.http.routers.<name>.rule label, sorted by name.
func ServiceFromLabels(name string, labels map[string]string) core.Service {
	svc := core.Service{Name: name, Labels: labels}

	for key, rule := range labels {
		if !strings.HasPrefix(key, routerPrefix) || !strings.HasSuffix(key, ".rule") {
			continue
		}
		routerName := strings.TrimSuffix(strings.TrimPrefix(key, routerPrefix), ".rule")
		hosts, paths := ParseRule(rule)
		svc.Routers = append(svc.Routers, core.Router{
			Name:        routerName,
			Hosts:       hosts,
			Paths:       paths,
			EntryPoints: SplitList(labels[routerPrefix+routerName+".entrypoints"]),
		})
	}

	slices.SortFunc(svc.Routers, func(a, b core.Router) int { return strings.Compare(a.Name, b.Name) })
	for _, r := range svc.Routers {
		for _, h := range r.Hosts {
			if !slices.Contains(svc.Hosts, h) {
				svc.Hosts = append(svc.Hosts, h)
			}
		}
	}
	return svc
}

// SplitList splits a comma-separated value, trimming spaces and dropping empties.
func SplitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
