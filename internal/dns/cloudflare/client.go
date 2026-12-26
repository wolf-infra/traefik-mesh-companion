package cloudflare

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/studiodrave/meshpost/internal/config"
	"github.com/studiodrave/meshpost/internal/core"
	provider "github.com/studiodrave/meshpost/internal/dns"
)

// Ensure Client implements the core.Processor interface at compile time
var _ core.Processor = (*Client)(nil)

type Client struct {
	cfCfg       *Config
	owner       string // DNS_OWNER; marks the records this instance manages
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
func New(pipelineCfg *config.Pipeline, exec *core.Executor, resync time.Duration, owner string, cleanupForce bool) (*Client, error) {
	cfCfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	slog.Info("External DNS enabled", "provider", "cloudflare", "filter", pipelineCfg.Filter(),
		"cleanup", pipelineCfg.Cleanup, "cleanup_force", cleanupForce, "target", cfCfg.Target, "owner", owner)

	c := newClient(cfCfg, pipelineCfg, exec, owner)
	c.resync = resync
	c.guard.Force = cleanupForce
	return c, nil
}

// newClient builds a Client for the real API. The live contract test uses it too.
func newClient(cfCfg *Config, pipelineCfg *config.Pipeline, exec *core.Executor, owner string) *Client {
	return &Client{
		cfCfg:       cfCfg,
		owner:       owner,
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

	mine := ownerPrefix + c.owner
	var errs []error
	for host := range activeHosts {
		// A record of a type that cannot coexist with Meshpost's is ours to fix (owned), ours to take
		// over (unowned and already exactly right), or in the way (anything else).
		var correct, stale, adopt, blocker *dnsRecord
		for i := range records {
			rec := &records[i]
			if rec.Name != host || !provider.CanBecome(rec.Type, recordType) {
				continue
			}
			exact := rec.Type == recordType && rec.Content == target
			switch {
			case rec.Comment == mine && exact:
				correct = rec
			case rec.Comment == mine:
				stale = cmp.Or(stale, rec)
			case exact && !strings.HasPrefix(rec.Comment, ownerPrefix):
				adopt = cmp.Or(adopt, rec)
			default:
				blocker = cmp.Or(blocker, rec)
			}
		}

		switch {
		case correct != nil:
		case stale != nil:
			errs = append(errs, c.exec.Run("update Cloudflare record", func() error {
				return c.editRecord(ctx, zoneID, stale.ID, desired(recordType, host, target, mine))
			}, "host", host, "target", target))
		case adopt != nil:
			// Made by hand or by Meshpost before 2.0: only the owner is added, its settings are kept.
			rec := *adopt
			rec.Comment = mine
			errs = append(errs, c.exec.Run("adopt Cloudflare record", func() error {
				return c.editRecord(ctx, zoneID, rec.ID, rec)
			}, "host", host, "target", target))
		case blocker != nil:
			errs = append(errs, blockedError(host, *blocker))
		default:
			errs = append(errs, c.exec.Run("create Cloudflare record", func() error {
				return c.createRecord(ctx, zoneID, desired(recordType, host, target, mine))
			}, "host", host, "target", target))
		}
	}

	if cleanup {
		for _, rec := range records {
			if rec.Comment == mine {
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

// ownerPrefix starts the comment of every record Meshpost manages; DNS_OWNER follows. The comment
// shows in the Cloudflare dashboard, so it stays readable.
const ownerPrefix = "managed-by: "

// blockedError explains why Meshpost cannot publish host: rec is in the way and is not its own.
func blockedError(host string, rec dnsRecord) error {
	if owner, ok := strings.CutPrefix(rec.Comment, ownerPrefix); ok {
		return fmt.Errorf("%s: its %s record is owned by %q, leaving it alone (another Meshpost instance publishes this host)", host, rec.Type, owner)
	}
	return fmt.Errorf("%s: its %s record to %s is not managed by Meshpost, leaving it alone (delete it, or set its comment to %q to hand it over)", host, rec.Type, rec.Content, ownerPrefix+"<DNS_OWNER>")
}

// desired is the record Meshpost wants: proxied, with automatic TTL (1), marked with its owner.
func desired(recordType, name, content, comment string) dnsRecord {
	return dnsRecord{Type: recordType, Name: name, Content: content, Proxied: true, TTL: 1, Comment: comment}
}
