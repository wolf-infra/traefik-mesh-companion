package gatus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	neturl "net/url"
	"slices"
	"strings"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/monitor"
)

var _ core.Processor = (*Client)(nil)

type Client struct {
	cfg     *Config
	exec    *core.Executor
	http    *http.Client
	tracked map[endpointKey]GatusEndpoint
}

// endpointKey identifies an endpoint in the bridge (names and groups may contain "/").
type endpointKey struct{ group, name string }

func keyOf(ep GatusEndpoint) endpointKey { return endpointKey{ep.Group, ep.Name} }

func New(exec *core.Executor) *Client {
	cfg := LoadConfig()
	if cfg == nil {
		slog.Debug("Gatus Bridge config not found, skipping initialization")
		return nil
	}

	return &Client{
		cfg:     cfg,
		exec:    exec,
		http:    &http.Client{Timeout: 10 * time.Second},
		tracked: make(map[endpointKey]GatusEndpoint),
	}
}

func (c *Client) Name() string { return "Gatus Bridge" }

// SyncState loads the endpoints the bridge already manages, so Process can update or remove them.
func (c *Client) SyncState() error {
	if c.cfg == nil {
		return nil
	}

	slog.Info("Syncing existing state from Gatus Bridge...")

	var endpoints []GatusEndpoint
	if err := c.call(http.MethodGet, "/api/v1/endpoints", nil, &endpoints, http.StatusOK); err != nil {
		return err
	}
	for _, ep := range endpoints {
		c.tracked[keyOf(ep)] = ep
	}

	slog.Info("Gatus state synchronized", "endpoints", len(endpoints))
	return nil
}

func (c *Client) Process(services []core.Service) error {
	if c.cfg == nil {
		return nil
	}

	var errs []error
	active := make(map[endpointKey]bool)

	for _, svc := range services {
		for _, router := range monitor.Routers(svc) {
			if !c.enabled(svc, router) {
				continue
			}
			payload := c.buildPayload(svc, router)
			if payload.URL == "" {
				continue
			}

			key := keyOf(payload)
			if active[key] {
				slog.Warn("Duplicate Gatus endpoint, keeping the first", "name", payload.Name, "group", payload.Group, "service", svc.Name)
				continue
			}
			active[key] = true

			existing, tracked := c.tracked[key]
			if tracked && sameEndpoint(existing, payload) {
				continue
			}
			// The bridge never overwrites an endpoint, so a changed one is deleted and re-added.
			if tracked {
				if err := c.DeleteEndpoint(payload.Name, payload.Group); err != nil {
					errs = append(errs, err)
					continue
				}
				delete(c.tracked, key)
			}
			if err := c.AddEndpoint(payload); err != nil {
				errs = append(errs, err)
				continue
			}
			c.tracked[key] = payload
		}
	}

	// Endpoints that are no longer discovered are removed.
	for key := range c.tracked {
		if active[key] {
			continue
		}
		if err := c.DeleteEndpoint(key.name, key.group); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(c.tracked, key)
	}

	return errors.Join(errs...)
}

// enabled applies mesh.gatus.enable (router, then service scope), else GATUS_AUTO_ENABLE.
func (c *Client) enabled(svc core.Service, router core.Router) bool {
	if val := lookup(svc, router, "enable"); val != "" {
		return strings.ToLower(val) == "true"
	}
	return c.cfg.AutoEnable
}

// lookup reads a gatus label with the usual hierarchy: mesh.routers.<r>.gatus.<key>, then
// traefik.http.routers.<r>.mesh.gatus.<key>, then mesh.gatus.<key>.
func lookup(svc core.Service, router core.Router, key string) string {
	r := router.Name
	if r == "default" {
		r = ""
	}
	return svc.Lookup(r, "gatus."+key)
}

// sameEndpoint compares the fields the bridge stores and returns. Body, Client and UI are not
// persisted by gatus-api-bridge, so comparing them would recreate the endpoint on every run.
func sameEndpoint(a, b GatusEndpoint) bool {
	return a.Name == b.Name && a.Group == b.Group && a.URL == b.URL && a.Method == b.Method &&
		a.Interval == b.Interval && slices.Equal(a.Conditions, b.Conditions) && maps.Equal(a.Headers, b.Headers)
}

func (c *Client) buildPayload(svc core.Service, router core.Router) GatusEndpoint {
	label := func(key string) string { return lookup(svc, router, key) }

	payload := GatusEndpoint{
		Name:     fmt.Sprintf("%s-%s", svc.Name, router.Name),
		Group:    "Infrastructure",
		Method:   "GET",
		Interval: "60s",
		Conditions: []string{
			"[STATUS] == 200",
			"[RESPONSE_TIME] < 500",
		},
	}

	payload.URL = monitor.URL(svc, router, label("url"))

	if val := label("name"); val != "" {
		payload.Name = val
	}
	if val := label("group"); val != "" {
		payload.Group = val
	}
	if val := label("method"); val != "" {
		payload.Method = strings.ToUpper(val)
	}
	if val := label("interval"); val != "" {
		payload.Interval = val
	}
	if val := label("body"); val != "" {
		payload.Body = val
	}

	if val := label("conditions"); val != "" {
		var conditions []string
		for _, c := range strings.Split(val, ",") {
			if c = strings.TrimSpace(c); c != "" {
				conditions = append(conditions, c)
			}
		}
		if len(conditions) > 0 {
			payload.Conditions = conditions
		}
	}

	if strings.ToLower(label("insecure")) == "true" {
		payload.Client = &GatusClient{Insecure: true}
	}

	if val := label("ui.description"); val != "" {
		payload.UI = &GatusUI{Description: val}
	}

	if val := label("headers"); val != "" {
		for _, pair := range strings.Split(val, ",") {
			name, value, ok := strings.Cut(pair, ":")
			if name = strings.TrimSpace(name); !ok || name == "" {
				continue
			}
			if payload.Headers == nil {
				payload.Headers = make(map[string]string)
			}
			payload.Headers[name] = strings.TrimSpace(value)
		}
	}

	return payload
}

func (c *Client) AddEndpoint(payload GatusEndpoint) error {
	return c.exec.Run("create Gatus endpoint", func() error {
		return c.call(http.MethodPost, "/api/v1/endpoints", &payload, nil, http.StatusOK, http.StatusCreated)
	}, "name", payload.Name, "group", payload.Group)
}

// DeleteEndpoint removes an endpoint. A 404 means the bridge already forgot it, which is fine.
func (c *Client) DeleteEndpoint(name, group string) error {
	return c.exec.Run("delete Gatus endpoint", func() error {
		query := neturl.Values{"name": {name}, "group": {group}}.Encode()
		return c.call(http.MethodDelete, "/api/v1/endpoints?"+query, nil, nil, http.StatusOK, http.StatusNotFound)
	}, "name", name, "group", group)
}

// call sends an authenticated request to the bridge. A non-nil body is sent as JSON, a non-nil
// out receives the decoded response, and any status outside ok is an error.
func (c *Client) call(method, path string, body *GatusEndpoint, out any, ok ...int) error {
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body) // a GatusEndpoint always marshals
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(method, c.cfg.BridgeURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("gatus bridge unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if !slices.Contains(ok, resp.StatusCode) {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: bridge returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding bridge response: %w", err)
	}
	return nil
}
