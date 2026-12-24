package kuma

import (
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// buildHTTPMonitor translates our mesh config into a Kuma API payload
func buildHTTPMonitor(cfg *Config, svc core.Service, router core.Router, resolvedURL string) *monitor.HTTP {
	mon := &monitor.HTTP{
		Base: monitor.Base{
			Interval:      cfg.DefaultInterval,
			MaxRetries:    cfg.DefaultMaxRetries,
			RetryInterval: cfg.DefaultRetryInterval,
			IsActive:      true,
		},
		HTTPDetails: monitor.HTTPDetails{
			Method:              "GET",
			AcceptedStatusCodes: slices.Clone(cfg.DefaultAcceptedStatusCodes),
			MaxRedirects:        cfg.DefaultMaxRedirects,
			IgnoreTLS:           false,
		},
	}

	mon.URL = resolvedURL
	if name := getMeshLabel(svc, router.Name, "name"); name != "" {
		mon.Name = name
	} else {
		mon.Name = fmt.Sprintf("%s (%s)", svc.Name, router.Name)
	}

	// Advanced configuration mapping
	if val := getMeshLabel(svc, router.Name, "description"); val != "" {
		mon.Description = &val
	}
	if val := getMeshLabel(svc, router.Name, "method"); val != "" {
		mon.Method = strings.ToUpper(val)
	}
	if val := getMeshLabel(svc, router.Name, "body"); val != "" {
		mon.Body = val
	}
	if val := getMeshLabel(svc, router.Name, "headers"); val != "" {
		mon.Headers = val
	}
	if val := getMeshLabel(svc, router.Name, "basic_auth_user"); val != "" {
		mon.BasicAuthUser = val
	}
	if val := getMeshLabel(svc, router.Name, "basic_auth_pass"); val != "" {
		mon.BasicAuthPass = val
	}
	if val, ok := getMeshBool(svc, router.Name, "ignore_tls"); ok {
		mon.IgnoreTLS = val
	}
	if val, ok := getMeshBool(svc, router.Name, "upside_down"); ok {
		mon.UpsideDown = val
	}
	// Uptime Kuma 2.x rejects intervals under 1 second (see monitor.Base in go-uptime-kuma-client).
	setInt(&mon.Interval, svc, router.Name, "interval", 1)
	setInt(&mon.RetryInterval, svc, router.Name, "retry_interval", 1)
	setInt(&mon.MaxRetries, svc, router.Name, "max_retries", 0)
	if val := getMeshLabel(svc, router.Name, "accepted_status_codes"); val != "" {
		var codes []string
		for _, code := range strings.Split(val, ",") {
			if code = strings.TrimSpace(code); code != "" {
				codes = append(codes, code)
			}
		}
		if len(codes) > 0 {
			mon.AcceptedStatusCodes = codes
		}
	}

	return mon
}

// setInt applies a whole-number label of at least minimum to dst. Anything else keeps the
// default in dst and is logged.
func setInt(dst *int64, svc core.Service, routerName, key string, minimum int64) {
	val := getMeshLabel(svc, routerName, key)
	if val == "" {
		return
	}
	i, err := strconv.ParseInt(val, 10, 64)
	if err != nil || i < minimum {
		slog.Warn(fmt.Sprintf("Ignoring label: expected a whole number of at least %d, keeping the default", minimum),
			"service", svc.Name, "router", routerName, "label", key, "value", val, "default", *dst)
		return
	}
	*dst = i
}

// formatTitleFromSlug formats slugs like "status-page" to "Status Page"
func formatTitleFromSlug(slug string) string {
	parts := strings.Split(slug, "-")
	for i, part := range parts {
		if r, size := utf8.DecodeRuneInString(part); size > 0 {
			parts[i] = string(unicode.ToUpper(r)) + part[size:]
		}
	}
	return strings.Join(parts, " ")
}
