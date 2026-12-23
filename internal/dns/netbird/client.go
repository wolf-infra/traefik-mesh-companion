package netbird

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	nbCfg       *Config
	pipelineCfg *config.Pipeline
	exec        *core.Executor

	httpClient *http.Client
	zoneMap    map[string]string

	resync     time.Duration    // DNS_RESYNC_INTERVAL; 0 disables
	now        func() time.Time // tests swap the clock
	lastResync time.Time        // when zones were last loaded

	lastHosts   map[string]bool
	lastIgnored map[string]bool

	guard core.DeleteGuard // delays and brakes cleanup
}

// New initializes the client. It requires the pipeline instructions and the global executor.
func New(pipelineCfg *config.Pipeline, exec *core.Executor, resync time.Duration, cleanupForce bool) *Client {
	nbCfg := LoadConfig()
	if nbCfg == nil {
		slog.Debug("NetBird configuration missing, skipping initialization")
		return nil
	}

	return &Client{
		nbCfg:       nbCfg,
		pipelineCfg: pipelineCfg,
		exec:        exec,
		httpClient:  &http.Client{Timeout: 10 * time.Second},
		zoneMap:     make(map[string]string),
		resync:      resync,
		now:         time.Now,
		guard:       core.DeleteGuard{Name: "NetBird", Force: cleanupForce},
	}
}

func (c *Client) Name() string { return "NetBird" }

func (c *Client) Init() error {
	if err := c.loadZones(); err != nil {
		return err
	}
	c.lastResync = c.now()
	slog.Info("Initialized NetBird Provider", "discovered_zones", len(c.zoneMap))
	return nil
}

// loadZones replaces the zone map; on failure the previous one is kept.
func (c *Client) loadZones() error {
	var zones []Zone
	if err := c.call(http.MethodGet, "/dns/zones", nil, &zones); err != nil {
		return fmt.Errorf("listing NetBird zones: %w", err)
	}
	zoneMap := make(map[string]string, len(zones))
	for _, z := range zones {
		zoneMap[z.Name] = z.ID
	}
	c.zoneMap = zoneMap
	return nil
}

func (c *Client) Process(services []core.Service) error {
	// Check if config exists before doing any work
	if c.nbCfg == nil {
		return nil
	}

	activeHosts, ignoredHosts := provider.SelectHosts(services, *c.pipelineCfg, "internal")

	// Every DNS_RESYNC_INTERVAL, pick up new zones and sync even if nothing changed, so records
	// edited or deleted by hand are repaired.
	resync := c.resync > 0 && c.now().Sub(c.lastResync) >= c.resync
	if resync {
		slog.Debug("Periodic NetBird resync")
		c.lastResync = c.now()
		if err := c.loadZones(); err != nil {
			slog.Warn("Failed to reload NetBird zones, keeping the previous list", "error", err)
		}
	}

	// Otherwise, trigger API calls only if the hosts changed, or deletions are waiting their turn
	if resync || c.guard.Pending() || !reflect.DeepEqual(c.lastHosts, activeHosts) || !reflect.DeepEqual(c.lastIgnored, ignoredHosts) {
		err := c.Sync(activeHosts, ignoredHosts, c.nbCfg.Target, c.pipelineCfg.Cleanup)
		if err == nil {
			c.lastHosts, c.lastIgnored = activeHosts, ignoredHosts
		} else {
			c.lastHosts, c.lastIgnored = nil, nil // retry on the next run, even if nothing changes
		}
		return err
	}

	return nil
}

func (c *Client) Sync(activeHosts map[string]bool, ignoredHosts map[string]bool, targetIP string, cleanup bool) error {
	activeByZone, unmatched := provider.GroupByZone(activeHosts, c.zoneMap)
	ignoredByZone, unmatchedIgnored := provider.GroupByZone(ignoredHosts, c.zoneMap)
	for _, host := range append(unmatched, unmatchedIgnored...) {
		slog.Warn("Skipping host: no matching NetBird zone found", "host", host)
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

	var errs []error
	var stale core.Cleanup
	for zoneID := range zonesToSync {
		if err := c.syncZone(zoneID, activeByZone[zoneID], ignoredByZone[zoneID], targetIP, cleanup, &stale); err != nil {
			slog.Error("Failed to sync NetBird zone", "zone_id", zoneID, "error", err)
			errs = append(errs, err)
		}
	}
	errs = append(errs, c.guard.Apply(stale))

	// Returning the error keeps Process from caching this state, so the next run retries.
	return errors.Join(errs...)
}

// syncZone creates and fixes the zone's records, and adds the owned records to remove to stale.
func (c *Client) syncZone(zoneID string, activeHosts map[string]bool, ignoredHosts map[string]bool, targetIP string, cleanup bool, stale *core.Cleanup) error {
	var currentRecords []Record
	if err := c.call(http.MethodGet, "/dns/zones/"+zoneID+"/records", nil, &currentRecords); err != nil {
		return err
	}

	var errs []error
	for host := range activeHosts {
		correct, stale := false, ""
		for _, rec := range currentRecords {
			if rec.Name != host {
				continue
			}
			if rec.Type == "A" && rec.Content == targetIP {
				correct = true
				break
			}
			if stale == "" && provider.CanBecome(rec.Type, "A") {
				stale = rec.ID
			}
		}
		switch {
		case correct:
		case stale != "":
			errs = append(errs, c.upsertRecord(http.MethodPut, stale, host, targetIP, zoneID))
		default:
			errs = append(errs, c.upsertRecord(http.MethodPost, "", host, targetIP, zoneID))
		}
	}

	if cleanup {
		for _, rec := range currentRecords {
			if rec.Content == targetIP && rec.Type == "A" {
				stale.Owned++
				if !activeHosts[rec.Name] && !ignoredHosts[rec.Name] {
					stale.Delete(zoneID+"/"+rec.ID, func() error { return c.deleteRecord(rec.ID, rec.Name, zoneID) })
				}
			}
		}
	}

	return errors.Join(errs...)
}

// --- Helpers ---

func (c *Client) upsertRecord(method, recordID, host, ip, zoneID string) error {
	action, path := "create NetBird record", "/dns/zones/"+zoneID+"/records"
	if method == http.MethodPut {
		action, path = "update NetBird record", path+"/"+recordID
	}
	return c.exec.Run(action, func() error {
		return c.call(method, path, &Record{Name: host, Type: "A", Content: ip, TTL: 300}, nil)
	}, "host", host, "target", ip)
}

func (c *Client) deleteRecord(recordID, host, zoneID string) error {
	return c.exec.Run("delete NetBird record", func() error {
		return c.call(http.MethodDelete, "/dns/zones/"+zoneID+"/records/"+recordID, nil, nil)
	}, "host", host)
}

// call sends an authenticated request to the NetBird API. A non-nil body is sent as JSON; a
// non-nil out receives the decoded response. Any status other than 200 is an error.
func (c *Client) call(method, path string, body *Record, out any) error {
	var reader io.Reader
	if body != nil {
		payload, _ := json.Marshal(body) // a Record always marshals
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(method, c.nbCfg.APIURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token "+c.nbCfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s returned status %d", method, path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
