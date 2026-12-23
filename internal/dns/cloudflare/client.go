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

	lastHosts   map[string]bool
	lastIgnored map[string]bool
}

// New initializes the client. It requires the pipeline instructions and the global executor.
func New(pipelineCfg *config.Pipeline, exec *core.Executor) *Client {
	cfCfg := LoadConfig()
	if cfCfg == nil {
		slog.Debug("Cloudflare configuration missing, skipping initialization")
		return nil
	}

	return newClient(cfCfg, pipelineCfg, exec)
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
	}
}

func (c *Client) Name() string { return "Cloudflare" }

func (c *Client) Init() error {
	zones, err := c.listZones(context.Background())
	if err != nil {
		return fmt.Errorf("failed to fetch zones from cloudflare: %w", err)
	}
	for _, z := range zones {
		c.zoneMap[z.Name] = z.ID
	}

	slog.Info("Initialized Cloudflare Provider", "discovered_zones", len(c.zoneMap))
	return nil
}

func (c *Client) Process(services []core.Service) error {
	if c.cfCfg == nil {
		return nil
	}

	activeHosts, ignoredHosts := provider.SelectHosts(services, *c.pipelineCfg, "external")

	// Compare state and trigger API calls only if changed
	if !reflect.DeepEqual(c.lastHosts, activeHosts) || !reflect.DeepEqual(c.lastIgnored, ignoredHosts) {
		err := c.Sync(activeHosts, ignoredHosts, c.cfCfg.Target, c.pipelineCfg.Cleanup)
		if err == nil {
			c.lastHosts = activeHosts
			c.lastIgnored = ignoredHosts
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
	for zoneID := range zonesToSync {
		if err := c.syncZone(ctx, zoneID, activeByZone[zoneID], ignoredByZone[zoneID], target, recordType, cleanup); err != nil {
			slog.Error("Failed to sync Cloudflare zone", "zone_id", zoneID, "error", err)
			errs = append(errs, err)
		}
	}

	// Returning the error keeps Process from caching this state, so the next run retries.
	return errors.Join(errs...)
}

func (c *Client) syncZone(ctx context.Context, zoneID string, activeHosts map[string]bool, ignoredHosts map[string]bool, target string, recordType string, cleanup bool) error {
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
			if !activeHosts[rec.Name] && !ignoredHosts[rec.Name] && rec.Content == target && rec.Type == recordType {
				errs = append(errs, c.exec.Run("delete Cloudflare record", func() error {
					return c.deleteRecord(ctx, zoneID, rec.ID)
				}, "host", rec.Name))
			}
		}
	}

	return errors.Join(errs...)
}

// desired is the record TMC wants: proxied, with automatic TTL (1).
func desired(recordType, name, content string) dnsRecord {
	return dnsRecord{Type: recordType, Name: name, Content: content, Proxied: true, TTL: 1}
}
