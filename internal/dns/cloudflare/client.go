package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"

	"github.com/cloudflare/cloudflare-go"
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

	api        *cloudflare.API
	apiOptions []cloudflare.Option // tests point the SDK at a fake API
	zoneMap    map[string]string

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

	return &Client{
		cfCfg:       cfCfg,
		pipelineCfg: pipelineCfg,
		exec:        exec,
		zoneMap:     make(map[string]string),
	}
}

func (c *Client) Name() string { return "Cloudflare" }

func (c *Client) Init() error {
	var err error
	c.api, err = cloudflare.NewWithAPIToken(c.cfCfg.Token, c.apiOptions...)
	if err != nil {
		return fmt.Errorf("failed to initialize cloudflare client: %w", err)
	}

	ctx := context.Background()
	zones, err := c.api.ListZones(ctx)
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
	rc := cloudflare.ZoneIdentifier(zoneID)
	records, _, err := c.api.ListDNSRecords(ctx, rc, cloudflare.ListDNSRecordsParams{})
	if err != nil {
		return err
	}

	proxied := true
	var errs []error

	for host := range activeHosts {
		exists := false
		for _, rec := range records {
			if rec.Name == host && provider.IsAddressRecord(rec.Type) {
				exists = true
				if rec.Content != target || rec.Type != recordType {
					errs = append(errs, c.exec.Run("update Cloudflare record", func() error {
						params := cloudflare.UpdateDNSRecordParams{
							ID: rec.ID, Type: recordType, Name: host, Content: target, Proxied: &proxied, TTL: 1,
						}
						_, err := c.api.UpdateDNSRecord(ctx, rc, params)
						return err
					}, "host", host, "target", target))
				}
				break
			}
		}

		if !exists {
			errs = append(errs, c.exec.Run("create Cloudflare record", func() error {
				params := cloudflare.CreateDNSRecordParams{
					Type: recordType, Name: host, Content: target, Proxied: &proxied, TTL: 1,
				}
				_, err := c.api.CreateDNSRecord(ctx, rc, params)
				return err
			}, "host", host, "target", target))
		}
	}

	if cleanup {
		for _, rec := range records {
			if !activeHosts[rec.Name] && !ignoredHosts[rec.Name] && rec.Content == target && rec.Type == recordType {
				errs = append(errs, c.exec.Run("delete Cloudflare record", func() error {
					return c.api.DeleteDNSRecord(ctx, rc, rec.ID)
				}, "host", rec.Name))
			}
		}
	}

	return errors.Join(errs...)
}
