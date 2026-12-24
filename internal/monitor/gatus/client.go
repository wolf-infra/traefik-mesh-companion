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

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	"github.com/wolf-361/traefik-mesh-companion/internal/monitor"
)

var _ core.Processor = (*Client)(nil)

type Client struct {
	cfg     *Config
	exec    *core.Executor
	http    *http.Client
	tracked map[endpointKey]GatusEndpoint
	// legacy holds endpoints without an owner header (made by hand, or by TMC before owner
	// headers). One is adopted only when TMC wants to create that exact name and group.
	legacy map[endpointKey]GatusEndpoint
	synced bool
	guard  core.DeleteGuard // delays and brakes cleanup
}

// ownerHeader carries Config.Owner on every endpoint TMC creates. Gatus endpoints have no tags,
// and headers are the only stored field that changes nothing users see; Gatus sends it with each
// check, which targets ignore.
const ownerHeader = "X-Managed-By"

// endpointKey identifies an endpoint in the bridge (names and groups may contain "/").
type endpointKey struct{ group, name string }

func keyOf(ep GatusEndpoint) endpointKey { return endpointKey{ep.Group, ep.Name} }

func New(exec *core.Executor, cleanupForce bool) (*Client, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	slog.Info("Monitoring enabled", "provider", "gatus", "bridge_url", config.Redact(cfg.BridgeURL),
		"owner", cfg.Owner, "auto_enable", cfg.AutoEnable, "cleanup", cfg.Cleanup, "cleanup_force", cleanupForce)

	return &Client{
		cfg:     cfg,
		exec:    exec,
		http:    &http.Client{Timeout: 10 * time.Second},
		tracked: make(map[endpointKey]GatusEndpoint),
		guard:   core.DeleteGuard{Name: "Gatus", Force: cleanupForce},
	}, nil
}

func (c *Client) Name() string { return "Gatus Bridge" }

// SyncState loads the endpoints this instance owns on the bridge, so Process can update or remove
// them. Endpoints added by hand or by another instance are never tracked, so never touched.
func (c *Client) SyncState() error {
	if c.cfg == nil {
		return nil
	}

	slog.Info("Syncing existing state from Gatus Bridge...")

	var endpoints []GatusEndpoint
	if err := c.call(http.MethodGet, "/api/v1/endpoints", nil, &endpoints, http.StatusOK); err != nil {
		return err
	}
	c.tracked = make(map[endpointKey]GatusEndpoint)
	c.legacy = make(map[endpointKey]GatusEndpoint)
	for _, ep := range endpoints {
		switch ep.Headers[ownerHeader] {
		case c.cfg.Owner:
			c.tracked[keyOf(ep)] = ep
		case "":
			c.legacy[keyOf(ep)] = ep
		}
	}
	c.synced = true

	slog.Info("Gatus state synchronized", "endpoints", len(endpoints), "owned", len(c.tracked))
	return nil
}

func (c *Client) Process(services []core.Service) error {
	if c.cfg == nil {
		return nil
	}
	// Without the bridge's state, a changed endpoint would be POSTed (a no-op on the bridge) and
	// a removed one never deleted, so nothing is written until a sync succeeds.
	if !c.synced {
		if err := c.SyncState(); err != nil {
			return fmt.Errorf("sync state: %w", err)
		}
	}

	var errs []error
	active := make(map[endpointKey]bool)

	for _, svc := range services {
		for _, router := range monitor.Routers(svc) {
			if !c.enabled(svc, router) {
				continue
			}
			payload := c.owned(c.buildPayload(svc, router))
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
			if old, ok := c.legacy[key]; ok && !tracked {
				slog.Info("adopting endpoint created by an older TMC", "name", payload.Name, "group", payload.Group)
				existing, tracked = old, true
			}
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
				delete(c.legacy, key)
			}
			if err := c.AddEndpoint(payload); err != nil {
				errs = append(errs, err)
				continue
			}
			c.tracked[key] = payload
		}
	}

	// Owned endpoints that are no longer discovered are removed (GATUS_CLEANUP), through the guard.
	stale := core.Cleanup{Owned: len(c.tracked)}
	for key := range c.tracked {
		if active[key] || !c.cfg.Cleanup {
			continue
		}
		stale.Delete(key.group+"\x00"+key.name, func() error {
			if err := c.DeleteEndpoint(key.name, key.group); err != nil {
				return err
			}
			delete(c.tracked, key)
			return nil
		})
	}
	errs = append(errs, c.guard.Apply(stale))

	return errors.Join(errs...)
}

// enabled applies mesh.gatus.enable (router, then service scope), else managed=false opts out,
// else GATUS_AUTO_ENABLE. Like Kuma, managed=true opts nothing in.
func (c *Client) enabled(svc core.Service, router core.Router) bool {
	if enabled, ok := svc.Bool(labelRouter(router), "gatus.enable"); ok {
		return enabled
	}
	if managed, ok := svc.Bool(labelRouter(router), "managed"); ok && !managed {
		return false
	}
	return c.cfg.AutoEnable
}

// lookup reads a gatus label with the usual hierarchy: mesh.routers.<r>.gatus.<key>, then
// traefik.http.routers.<r>.mesh.gatus.<key>, then mesh.gatus.<key>.
func lookup(svc core.Service, router core.Router, key string) string {
	return svc.Lookup(labelRouter(router), "gatus."+key)
}

// labelRouter maps the synthetic "default" router (router-less services) to service scope.
func labelRouter(router core.Router) string {
	if router.Name == "default" {
		return ""
	}
	return router.Name
}

// sameEndpoint compares the fields the bridge stores and returns. Body, Client and UI are not
// persisted by gatus-api-bridge, so comparing them would recreate the endpoint on every run.
func sameEndpoint(a, b GatusEndpoint) bool {
	return a.Name == b.Name && a.Group == b.Group && a.URL == b.URL && a.Method == b.Method &&
		a.Interval == b.Interval && slices.Equal(a.Conditions, b.Conditions) && maps.Equal(a.Headers, b.Headers)
}

// owned returns ep marked with this instance's owner header.
func (c *Client) owned(ep GatusEndpoint) GatusEndpoint {
	headers := maps.Clone(ep.Headers)
	if headers == nil {
		headers = make(map[string]string)
	}
	headers[ownerHeader] = c.cfg.Owner
	ep.Headers = headers
	return ep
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

	if insecure, _ := svc.Bool(labelRouter(router), "gatus.insecure"); insecure {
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

// AddEndpoint creates an endpoint. The bridge never overwrites: a name/group it already has
// answers 200 "exists" unchanged, which is an error here since the payload was not applied.
func (c *Client) AddEndpoint(payload GatusEndpoint) error {
	return c.exec.Run("create Gatus endpoint", func() error {
		var resp struct {
			Status string `json:"status"`
		}
		if err := c.call(http.MethodPost, "/api/v1/endpoints", &payload, &resp, http.StatusOK, http.StatusCreated); err != nil {
			return err
		}
		if resp.Status == "exists" {
			return fmt.Errorf("endpoint %s/%s already exists on the bridge and is not owned by %q", payload.Group, payload.Name, c.cfg.Owner)
		}
		return nil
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
