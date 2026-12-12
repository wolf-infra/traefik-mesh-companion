package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"

	"github.com/cloudflare/cloudflare-go/v6"
	"github.com/cloudflare/cloudflare-go/v6/dns"
	"github.com/cloudflare/cloudflare-go/v6/option"
	"github.com/cloudflare/cloudflare-go/v6/zones"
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

	api        *cloudflare.Client
	apiOptions []option.RequestOption // tests point the SDK at a fake API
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

// Largest page sizes the API accepts: the SDK pages until it gets an empty page, so big pages
// mean one request plus that final empty one for most accounts.
const (
	zonesPerPage   = 50
	recordsPerPage = 5000
)

func (c *Client) Init() error {
	c.api = cloudflare.NewClient(append([]option.RequestOption{option.WithAPIToken(c.cfCfg.Token)}, c.apiOptions...)...)

	found := make(map[string]string)
	iter := c.api.Zones.ListAutoPaging(context.Background(), zones.ZoneListParams{PerPage: cloudflare.F(float64(zonesPerPage))})
	for iter.Next() {
		z := iter.Current()
		found[z.Name] = z.ID
	}
	if err := iter.Err(); err != nil {
		return fmt.Errorf("failed to fetch zones from cloudflare: %w", err)
	}
	for name, id := range found {
		c.zoneMap[name] = id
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
	var records []dns.RecordResponse
	iter := c.api.DNS.Records.ListAutoPaging(ctx, dns.RecordListParams{ZoneID: cloudflare.F(zoneID), PerPage: cloudflare.F(float64(recordsPerPage))})
	for iter.Next() {
		records = append(records, iter.Current())
	}
	if err := iter.Err(); err != nil {
		return err
	}

	var errs []error
	for host := range activeHosts {
		exists := false
		for _, rec := range records {
			if rec.Name == host && provider.IsAddressRecord(string(rec.Type)) {
				exists = true
				if rec.Content != target || string(rec.Type) != recordType {
					errs = append(errs, c.exec.Run("update Cloudflare record", func() error {
						_, err := c.api.DNS.Records.Edit(ctx, rec.ID, dns.RecordEditParams{
							ZoneID: cloudflare.F(zoneID), Body: recordBody(recordType, host, target),
						})
						return err
					}, "host", host, "target", target))
				}
				break
			}
		}

		if !exists {
			errs = append(errs, c.exec.Run("create Cloudflare record", func() error {
				_, err := c.api.DNS.Records.New(ctx, dns.RecordNewParams{
					ZoneID: cloudflare.F(zoneID), Body: recordBody(recordType, host, target),
				})
				return err
			}, "host", host, "target", target))
		}
	}

	if cleanup {
		for _, rec := range records {
			if !activeHosts[rec.Name] && !ignoredHosts[rec.Name] && rec.Content == target && string(rec.Type) == recordType {
				errs = append(errs, c.exec.Run("delete Cloudflare record", func() error {
					_, err := c.api.DNS.Records.Delete(ctx, rec.ID, dns.RecordDeleteParams{ZoneID: cloudflare.F(zoneID)})
					return err
				}, "host", rec.Name))
			}
		}
	}

	return errors.Join(errs...)
}

// body is a record payload accepted by both create and edit.
type body interface {
	dns.RecordNewParamsBodyUnion
	dns.RecordEditParamsBodyUnion
}

// recordBody builds a proxied record with automatic TTL.
func recordBody(recordType, name, content string) body {
	proxied, ttl := cloudflare.F(true), cloudflare.F(dns.TTL1)
	switch recordType {
	case "A":
		return dns.ARecordParam{Type: cloudflare.F(dns.ARecordTypeA), Name: cloudflare.F(name), Content: cloudflare.F(content), Proxied: proxied, TTL: ttl}
	case "AAAA":
		return dns.AAAARecordParam{Type: cloudflare.F(dns.AAAARecordTypeAAAA), Name: cloudflare.F(name), Content: cloudflare.F(content), Proxied: proxied, TTL: ttl}
	default:
		return dns.CNAMERecordParam{Type: cloudflare.F(dns.CNAMERecordTypeCNAME), Name: cloudflare.F(name), Content: cloudflare.F(content), Proxied: proxied, TTL: ttl}
	}
}
