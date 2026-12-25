package kuma

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/config"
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
	coordinator   *Coordinator // one for the process lifetime: it outlives reconnects

	// tracked maps URL+name to a monitor ID, so a router resolving to an existing monitor
	// (from Kuma or created earlier) reuses it instead of creating a duplicate.
	tracked map[string]int64

	mu         sync.Mutex
	connecting bool
	synced     bool
	failing    bool        // the last dial failed: a repeat failure logs at debug
	nextDial   time.Time   // after a failed dial, no new one before this
	lost       atomic.Bool // the coordinator saw the connection drop: the next cycle reconnects
}

func New(exec *core.Executor) (*Client, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	slog.Info("Monitoring enabled", "provider", "kuma", "url", config.Redact(cfg.URL),
		"username", cfg.Username, "auto_enable", cfg.AutoEnable, "autosetup", cfg.Autosetup,
		"coordinator", cfg.coordinatorRole(), "global_status_page", cfg.GlobalStatusPageSlug)

	return newClient(cfg, exec), nil
}

// newClient builds a Client from cfg and starts connecting. The contract test uses it too, so
// it exercises the same wiring (coordinator included) as production.
func newClient(cfg *Config, exec *core.Executor) *Client {
	c := &Client{
		cfg:     cfg,
		exec:    exec,
		dial:    dialKuma,
		tracked: make(map[string]int64),
	}
	if cfg.Autosetup {
		c.dial = dialKumaAutosetup
		if c.dryRun() {
			c.dial = dialKumaAutosetupDryRun
		}
	}
	c.coordinator = NewCoordinator(cfg, c.dryRun(), c.statusPages, c.connectionLost)

	_ = c.ensureConnected()
	return c
}

// redialDelay is the least time between failed dials. Startup calls ensureConnected three
// times within milliseconds (New, SyncState, the first Process): an unreachable Kuma fails
// fast, so without it each call would dial again.
var redialDelay = 10 * time.Second

func (c *Client) dryRun() bool { return c.exec != nil && c.exec.DryRun }

// ensureConnected returns nil once connected. Otherwise it starts a background connection
// attempt (if none is running and the last failure is not too recent) and returns an error,
// so callers skip this cycle.
func (c *Client) ensureConnected() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.client != nil {
		return nil
	}

	if c.connecting {
		return fmt.Errorf("connection currently initializing in background")
	}
	if time.Now().Before(c.nextDial) {
		return fmt.Errorf("last connection attempt failed, retrying after %s", c.nextDial.Format(time.TimeOnly))
	}

	c.connecting = true
	slog.Debug("Connecting to Uptime Kuma Socket.io...", "url", c.cfg.URL)

	go func() {
		client, err := c.dial(context.Background(), c.cfg.URL, c.cfg.Username, c.cfg.Password)

		c.mu.Lock()
		defer c.mu.Unlock()
		c.connecting = false

		if err != nil {
			c.nextDial = time.Now().Add(redialDelay)
			log := slog.Warn // once per failure streak
			if c.failing {
				log = slog.Debug
			}
			log("Background Uptime Kuma connection failed, will retry next cycle", "error", err)
			c.failing = true
			return
		}

		c.connect(client)
		if c.failing {
			slog.Info("Reconnected to Uptime Kuma")
		} else {
			slog.Info("Successfully connected to Uptime Kuma")
		}
		c.failing = false
	}()

	return fmt.Errorf("connection started in background")
}

// connect installs a new connection, wrapped in dry run so nothing it does writes to Kuma.
// The caller holds c.mu.
func (c *Client) connect(api kumaAPI) {
	if c.dryRun() {
		api = newDryRunKuma(api)
	}
	c.client = api
	c.statusManager = NewStatusPageManager(api, c.cfg)
	c.tagManager = NewTagManager(api, c.cfg)
	c.synced = false
}

// resetClient drops the connection, so the next ensureConnected dials again and re-syncs.
func (c *Client) resetClient() {
	c.mu.Lock()
	old := c.client
	c.client = nil
	c.statusManager = nil
	c.tagManager = nil
	c.synced = false
	c.mu.Unlock()

	if old != nil {
		_ = old.Disconnect() // dead or unwanted either way: nothing to do if it fails
	}
}

// statusPages returns the current connection's StatusPageManager, nil while disconnected.
func (c *Client) statusPages() *StatusPageManager {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statusManager
}

// connectionLost marks the connection dead from another goroutine; the next Process resets it.
func (c *Client) connectionLost() { c.lost.Store(true) }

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
	c.coordinator.forgetAll()

	c.mu.Lock()
	c.synced = true
	c.mu.Unlock()

	slog.Info("Uptime Kuma state synchronized", "monitors", len(c.tracked))
	return nil
}

func (c *Client) Process(services []core.Service) error {
	if c.lost.Swap(false) {
		c.resetClient()
	}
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
				id, err := c.client.CreateMonitor(ctx, httpMonitor)
				if id != 0 || err == nil { // an ID also comes with ErrUpdateEventTimeout: the monitor exists
					monitorID = id // 0 in dry run: tracked, so it is reported once, not every cycle
					c.tracked[dedupeKey] = id
				}
				switch {
				case errors.Is(err, kumaClient.ErrUpdateEventTimeout) && !errors.Is(err, kumaClient.ErrConnectionLost):
					slog.Info("Monitor created, Kuma's confirmation did not arrive in time", "name", httpMonitor.Name, "id", id)
				case err != nil:
					errs = append(errs, fmt.Errorf("creating monitor %q: %w", httpMonitor.Name, err))
					continue
				case id != 0:
					slog.Info("Created Uptime Kuma monitor", "name", httpMonitor.Name, "id", id)
				}
			}

			if monitorID != 0 { // 0 in dry run: nothing to tag or attach
				labels := statusLabels(svc, router.Name)
				if err := c.tagManager.ProcessTags(ctx, monitorID, labels); err != nil {
					errs = append(errs, err)
				}
				c.coordinator.RequestAttach(AttachPayload{
					MonitorID:   monitorID,
					MonitorName: httpMonitor.Name,
					Hosts:       svc.Hosts,
					Labels:      labels,
				})
			}
		}
	}

	err := errors.Join(errs...)
	if errors.Is(err, kumaClient.ErrConnectionLost) {
		// The library does not reconnect a dropped connection: dial a new one next cycle.
		c.resetClient()
	}
	return err
}
