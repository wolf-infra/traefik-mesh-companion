package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
	provider "github.com/wolf-361/traefik-mesh-companion/internal/dns"
)

// Ensure Client implements the core.Processor interface at compile time
var _ core.Processor = (*Client)(nil)

type Client struct {
	cfCfg       *Config
	pipelineCfg *config.Pipeline
	exec        *core.Executor

	http    *http.Client
	baseURL string        // apiURL; tests point it at a fake API
	backoff time.Duration // first retry wait; zero in tests
	zoneMap map[string]string

	resync     time.Duration    // DNS_RESYNC_INTERVAL; 0 disables
	now        func() time.Time // tests swap the clock
	lastResync time.Time        // when zones were last loaded

	lastHosts   map[string]bool
	lastIgnored map[string]bool

	guard core.DeleteGuard // delays and brakes cleanup
}

// New initializes the client. It requires the pipeline instructions and the global executor.
func New(pipelineCfg *config.Pipeline, exec *core.Executor, resync time.Duration, cleanupForce bool) *Client {
	cfCfg := LoadConfig()
	if cfCfg == nil {
		slog.Debug("Cloudflare configuration missing, skipping initialization")
		return nil
	}

	c := newClient(cfCfg, pipelineCfg, exec)
	c.resync = resync
	c.guard.Force = cleanupForce
	return c
}

// newClient builds a Client for the real API. The live contract test uses it too.
func newClient(cfCfg *Config, pipelineCfg *config.Pipeline, exec *core.Executor) *Client {
	return &Client{
		cfCfg:       cfCfg,
		pipelineCfg: pipelineCfg,
		exec:        exec,
		http:        &http.Client{Timeout: 30 * time.Second},
		baseURL:     apiURL,
		backoff:     time.Second,
		zoneMap:     make(map[string]string),
		now:         time.Now,
		guard:       core.DeleteGuard{Name: "Cloudflare"},
	}
}

func (c *Client) Name() string { return "Cloudflare" }

func (c *Client) Init() error {
	if err := c.loadZones(); err != nil {
		return err
	}
	c.lastResync = c.now()
	slog.Info("Initialized Cloudflare Provider", "discovered_zones", len(c.zoneMap))
	return nil
}

// loadZones replaces the zone map; on failure the previous one is kept.
func (c *Client) loadZones() error {
	zones, err := c.listZones(context.Background())
	if err != nil {
		return fmt.Errorf("failed to fetch zones from cloudflare: %w", err)
	}
	zoneMap := make(map[string]string, len(zones))
	for _, z := range zones {
		zoneMap[z.Name] = z.ID
	}
	c.zoneMap = zoneMap
	return nil
}

func (c *Client) Process(services []core.Service) error {
	if c.cfCfg == nil {
		return nil
	}

	activeHosts, ignoredHosts := provider.SelectHosts(services, *c.pipelineCfg, "external")

	// Every DNS_RESYNC_INTERVAL, pick up new zones and sync even if nothing changed, so records
	// edited or deleted by hand are repaired.
	resync := c.resync > 0 && c.now().Sub(c.lastResync) >= c.resync
	if resync {
		slog.Debug("Periodic Cloudflare resync")
		c.lastResync = c.now()
		if err := c.loadZones(); err != nil {
			slog.Warn("Failed to reload Cloudflare zones, keeping the previous list", "error", err)
		}
	}

	// Otherwise, trigger API calls only if the hosts changed, or deletions are waiting their turn
	if resync || c.guard.Pending() || !reflect.DeepEqual(c.lastHosts, activeHosts) || !reflect.DeepEqual(c.lastIgnored, ignoredHosts) {
		err := c.Sync(activeHosts, ignoredHosts, c.cfCfg.Target, c.pipelineCfg.Cleanup)
		if err == nil {
			c.lastHosts, c.lastIgnored = activeHosts, ignoredHosts
		} else {
			c.lastHosts, c.lastIgnored = nil, nil // retry on the next run, even if nothing changes
		}
		return err
	}

	return nil
}

func (c *Client) Sync(activeHosts map[string]bool, ignoredHosts map[string]bool, target string, cleanup bool) error {
	recordType := "CNAME"
	if ip := net.ParseIP(target); ip != nil {
		recordType = "AAAA"
		if ip.To4() != nil {
			recordType = "A"
		}
	}

	activeByZone, unmatched := provider.GroupByZone(activeHosts, c.zoneMap)
	ignoredByZone, unmatchedIgnored := provider.GroupByZone(ignoredHosts, c.zoneMap)
	for _, host := range append(unmatched, unmatchedIgnored...) {
		slog.Warn("Skipping host: no matching Cloudflare zone found", "host", host)
	}

	zonesToSync := make(map[string]bool)
	for zoneID := range activeByZone {
		zonesToSync[zoneID] = true
	}
	for zoneID := range ignoredByZone {
		zonesToSync[zoneID] = true
	}
	if cleanup {
		for _, zoneID := range c.zoneMap {
			zonesToSync[zoneID] = true
		}
	}

	ctx := context.Background()
	var errs []error
	var stale core.Cleanup
	for zoneID := range zonesToSync {
		if err := c.syncZone(ctx, zoneID, activeByZone[zoneID], ignoredByZone[zoneID], target, recordType, cleanup, &stale); err != nil {
			slog.Error("Failed to sync Cloudflare zone", "zone_id", zoneID, "error", err)
			errs = append(errs, err)
		}
	}
	errs = append(errs, c.guard.Apply(stale))

	// Returning the error keeps Process from caching this state, so the next run retries.
	return errors.Join(errs...)
}

// syncZone creates and fixes the zone's records, and adds the owned records to remove to stale.
func (c *Client) syncZone(ctx context.Context, zoneID string, activeHosts map[string]bool, ignoredHosts map[string]bool, target string, recordType string, cleanup bool, stale *core.Cleanup) error {
	records, err := c.listRecords(ctx, zoneID)
	if err != nil {
		return err
	}

	var errs []error
	for host := range activeHosts {
		correct, stale := false, ""
		for _, rec := range records {
			if rec.Name != host {
				continue
			}
			if rec.Type == recordType && rec.Content == target {
				correct = true
				break
			}
			if stale == "" && provider.CanBecome(rec.Type, recordType) {
				stale = rec.ID
			}
		}

		switch {
		case correct:
		case stale != "":
			errs = append(errs, c.exec.Run("update Cloudflare record", func() error {
				return c.editRecord(ctx, zoneID, stale, desired(recordType, host, target))
			}, "host", host, "target", target))
		default:
			errs = append(errs, c.exec.Run("create Cloudflare record", func() error {
				return c.createRecord(ctx, zoneID, desired(recordType, host, target))
			}, "host", host, "target", target))
		}
	}

	if cleanup {
		for _, rec := range records {
			if rec.Content == target && rec.Type == recordType {
				stale.Owned++
				if !activeHosts[rec.Name] && !ignoredHosts[rec.Name] {
					stale.Delete(zoneID+"/"+rec.ID, func() error {
						return c.exec.Run("delete Cloudflare record", func() error {
							return c.deleteRecord(ctx, zoneID, rec.ID)
						}, "host", rec.Name)
					})
				}
			}
		}
	}

	return errors.Join(errs...)
}

// desired is the record TMC wants: proxied, with automatic TTL (1).
func desired(recordType, name, content string) dnsRecord {
	return dnsRecord{Type: recordType, Name: name, Content: content, Proxied: true, TTL: 1}
}
