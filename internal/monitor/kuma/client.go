package kuma

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	meshmonitor "github.com/wolf-361/traefik-mesh-companion/internal/monitor"
)

var _ core.Processor = (*Client)(nil)

type Client struct {
	cfg           *Config
	exec          *core.Executor
	dial          func(ctx context.Context, url, username, password string) (kumaAPI, error)
	client        kumaAPI
	statusManager *StatusPageManager
	tagManager    *TagManager
	coordinator   *Coordinator

	// tracked maps URL+name to a monitor ID, so a router resolving to an existing monitor
	// (from Kuma or created earlier) reuses it instead of creating a duplicate.
	tracked map[string]int64

	mu         sync.Mutex
	connecting bool
	synced     bool
}

func New(exec *core.Executor) *Client {
	cfg := LoadConfig()
	if cfg == nil {
		slog.Debug("Uptime Kuma Client config not found, skipping initialization")
		return nil
	}

	c := &Client{
		cfg:     cfg,
		exec:    exec,
		dial:    dialKuma,
		tracked: make(map[string]int64),
	}
	if cfg.Autosetup {
		c.dial = dialKumaAutosetup
	}

	_ = c.ensureConnected()
	return c
}

// ensureConnected returns nil once connected. Otherwise it starts a background connection
// attempt (if none is running) and returns an error, so callers skip this cycle.
func (c *Client) ensureConnected() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.client != nil {
		return nil
	}

	if c.connecting {
		return fmt.Errorf("connection currently initializing in background")
	}

	c.connecting = true
	slog.Debug("Connecting to Uptime Kuma Socket.io...", "url", c.cfg.URL)

	go func() {
		client, err := c.dial(context.Background(), c.cfg.URL, c.cfg.Username, c.cfg.Password)

		c.mu.Lock()
		defer c.mu.Unlock()
		c.connecting = false

		if err != nil {
			slog.Warn("Background Uptime Kuma connection failed, will retry next cycle", "error", err)
			return
		}

		c.client = client
		c.statusManager = NewStatusPageManager(client, c.cfg)
		c.coordinator = NewCoordinator(c.cfg, c.statusManager)
		c.tagManager = NewTagManager(client, c.cfg)
		c.synced = false
		slog.Info("Successfully connected to Uptime Kuma")
	}()

	return fmt.Errorf("connection started in background")
}

func (c *Client) resetClient() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.client = nil
	c.statusManager = nil
	c.coordinator = nil
	c.tagManager = nil
	c.synced = false
}

func (c *Client) Name() string { return "Uptime Kuma" }

func (c *Client) SyncState() error {
	if err := c.ensureConnected(); err != nil {
		slog.Debug("Uptime Kuma connection not ready during initial sync. Will lazy-sync later.", "status", err)
		return nil
	}
	return c.doSync()
}

func (c *Client) doSync() error {
	slog.Info("Syncing existing state from Uptime Kuma...")
	monitors, err := c.client.GetMonitors(context.Background())
	if err != nil {
		c.resetClient()
		return fmt.Errorf("failed to fetch monitors: %w", err)
	}

	for _, m := range monitors {
		var httpMon monitor.HTTP
		if err := m.As(&httpMon); err == nil && httpMon.URL != "" {
			c.tracked[httpMon.URL+httpMon.Name] = m.ID

			var existingTags []int64
			for _, t := range httpMon.Tags {
				existingTags = append(existingTags, t.TagID)
			}
			c.tagManager.SeedMonitorTags(m.ID, existingTags)
		}
	}

	if err := c.statusManager.SyncState(context.Background()); err != nil {
		slog.Warn("Failed to sync status page state, UI groupings might be inconsistent", "error", err)
	}

	if err := c.tagManager.SyncState(context.Background()); err != nil {
		slog.Warn("Failed to sync tags", "error", err)
	}

	c.mu.Lock()
	c.synced = true
	c.mu.Unlock()

	slog.Info("Uptime Kuma state synchronized", "monitors", len(c.tracked))
	return nil
}

func (c *Client) Process(services []core.Service) error {
	if err := c.ensureConnected(); err != nil {
		return nil // still connecting: the next cycle picks it up
	}

	c.mu.Lock()
	needsSync := !c.synced
	c.mu.Unlock()

	if needsSync {
		if err := c.doSync(); err != nil {
			return fmt.Errorf("lazy sync: %w", err)
		}
	}

	ctx := context.Background()
	var errs []error
	for _, svc := range services {
		for _, router := range meshmonitor.Routers(svc) {
			if bindingSlug := getMeshLabel(svc, router.Name, "status_page_binding"); bindingSlug != "" && len(router.Hosts) > 0 {
				domain := router.Hosts[0]
				if err := c.statusManager.BindDomain(ctx, bindingSlug, domain); err != nil {
					errs = append(errs, fmt.Errorf("binding %s to status page %q: %w", domain, bindingSlug, err))
				}
			}

			if !isEnabled(svc, router.Name, c.cfg.AutoEnable) {
				continue
			}

			monitorURL := resolveMonitorURL(svc, router)
			if monitorURL == "" {
				continue
			}

			httpMonitor := buildHTTPMonitor(c.cfg, svc, router, monitorURL)
			dedupeKey := monitorURL + httpMonitor.Name

			monitorID, exists := c.tracked[dedupeKey]
			if !exists {
				err := c.exec.Run("create Uptime Kuma monitor", func() error {
					id, err := c.client.CreateMonitor(ctx, httpMonitor)
					if id != 0 { // also returned with ErrUpdateEventTimeout: the monitor exists
						monitorID = id
						c.tracked[dedupeKey] = id
					}
					if errors.Is(err, kumaClient.ErrUpdateEventTimeout) && !errors.Is(err, kumaClient.ErrConnectionLost) {
						slog.Info("Monitor created, Kuma's confirmation did not arrive in time", "name", httpMonitor.Name, "id", id)
						return nil
					}
					return err
				}, "name", httpMonitor.Name)
				if err != nil {
					errs = append(errs, err)
					continue
				}
			}

			if monitorID != 0 { // 0 in dry run: nothing to tag or attach
				if err := c.tagManager.ProcessTags(ctx, monitorID, svc.Labels); err != nil {
					errs = append(errs, err)
				}
				c.coordinator.RequestAttach(AttachPayload{
					MonitorID:   monitorID,
					MonitorName: httpMonitor.Name,
					Hosts:       svc.Hosts,
					Labels:      svc.Labels,
				})
			}
		}
	}
	return errors.Join(errs...)
}
