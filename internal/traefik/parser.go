package traefik

import (
	"regexp"
	"strings"
)

// matcherRegex finds Host(...), PathPrefix(...) and Path(...) matchers, with an optional "!"
// negation. \b keeps look-alikes such as XHost( out; HostRegexp( and HostSNI( never match
// because the name must be followed directly by "(".
var matcherRegex = regexp.MustCompile(`(?i)(!?)\s*\b(Host|PathPrefix|Path)\((.*?)\)`)

// ParseRule takes a raw Traefik router rule string and extracts its hosts and paths, in the
// order they appear. Negated matchers (!Host(...)) are skipped: they exclude traffic.
// It uses a lightweight regex engine to avoid importing Traefik's internal AST,
// keeping the companion fast, robust, and completely independent.
func ParseRule(ruleStr string) ([]string, []string) {
	var hosts, paths []string
	for _, m := range matcherRegex.FindAllStringSubmatch(ruleStr, -1) {
		if m[1] == "!" {
			continue
		}
		values := splitValues(m[3])
		if strings.EqualFold(m[2], "Host") {
			hosts = append(hosts, values...)
		} else {
			paths = append(paths, values...)
		}
	}
	return hosts, paths
}

// splitValues splits a matcher's arguments and strips spaces, backticks and quotes.
func splitValues(args string) []string {
	var out []string
	for _, part := range strings.Split(args, ",") {
		if clean := strings.TrimSpace(strings.Trim(strings.TrimSpace(part), "`'\"")); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}
