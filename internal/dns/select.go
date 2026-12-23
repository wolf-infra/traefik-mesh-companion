package provider

import (
	"strings"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const entryPointsFilter = "traefik.http.routers.*.entrypoints"

// SelectHosts decides which hosts a DNS pipeline ("internal" or "external") manages.
// Active hosts get records; ignored hosts (mesh.managed=false) are protected from cleanup.
func SelectHosts(services []core.Service, p config.Pipeline, scope string) (active, ignored map[string]bool) {
	active = make(map[string]bool)
	ignored = make(map[string]bool)

	for _, svc := range services {
		for _, r := range svc.Routers {
			if !selected(svc, r, p, scope) {
				continue
			}
			hosts := r.Hosts
			if len(hosts) == 0 {
				hosts = svc.Hosts
			}
			bucket := active
			if strings.ToLower(svc.Lookup(r.Name, "managed")) == "false" {
				bucket = ignored
			}
			for _, h := range hosts {
				// DNS names are case-insensitive and APIs return them lowercase without the root dot.
				if h = strings.TrimSuffix(strings.ToLower(h), "."); h != "" {
					bucket[h] = true
				}
			}
		}
	}
	return active, ignored
}

// selected applies, in order: the mesh.dns.<scope> override, then the pipeline filter.
func selected(svc core.Service, r core.Router, p config.Pipeline, scope string) bool {
	switch strings.ToLower(svc.Lookup(r.Name, "dns."+scope)) {
	case "true":
		return true
	case "false":
		return false
	}
	if p.FilterLabel == "" || p.FilterValue == "" {
		return true
	}
	return matchFilter(filterValue(svc, r, p.FilterLabel), p.FilterValue)
}

// filterValue resolves the pipeline filter label for one router.
func filterValue(svc core.Service, r core.Router, label string) string {
	switch {
	case label == entryPointsFilter:
		return strings.Join(r.EntryPoints, ",")
	case strings.Contains(label, "*"):
		return svc.Labels[strings.Replace(label, "*", r.Name, 1)]
	default:
		return svc.Labels[label]
	}
}

// matchFilter reports whether one of the comma-separated items of value equals one of the
// comma-separated filters. Items are trimmed and compared case-sensitively, like Traefik names:
// the filter https does not select the entrypoint https-lan.
func matchFilter(value, filters string) bool {
	for _, v := range strings.Split(value, ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		for _, f := range strings.Split(filters, ",") {
			if strings.TrimSpace(f) == v {
				return true
			}
		}
	}
	return false
}
