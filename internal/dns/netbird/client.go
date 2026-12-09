package netbird

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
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

	lastHosts   map[string]bool
	lastIgnored map[string]bool
}

// New initializes the client. It requires the pipeline instructions and the global executor.
func New(pipelineCfg *config.Pipeline, exec *core.Executor) *Client {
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
	}
}

func (c *Client) Name() string { return "NetBird" }

func (c *Client) Init() error {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/dns/zones", c.nbCfg.APIURL), nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Add("Authorization", "Token "+c.nbCfg.Token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to connect to NetBird API: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			slog.Debug("failed to close response body", "error", closeErr)
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("netbird API returned status %d", resp.StatusCode)
	}

	var zones []Zone
	if err := json.NewDecoder(resp.Body).Decode(&zones); err != nil {
		return fmt.Errorf("failed to decode zones JSON: %w", err)
	}

	for _, z := range zones {
		c.zoneMap[z.Name] = z.ID
	}

	slog.Info("Initialized NetBird Provider", "discovered_zones", len(c.zoneMap))
	return nil
}

func (c *Client) Process(services []core.Service) error {
	// Check if config exists before doing any work
	if c.nbCfg == nil {
		return nil
	}

	activeHosts, ignoredHosts := provider.SelectHosts(services, *c.pipelineCfg, "internal")

	// Compare state and trigger API calls only if changed
	if !reflect.DeepEqual(c.lastHosts, activeHosts) || !reflect.DeepEqual(c.lastIgnored, ignoredHosts) {
		err := c.Sync(activeHosts, ignoredHosts, c.nbCfg.Target, c.pipelineCfg.Cleanup)
		if err == nil {
			c.lastHosts = activeHosts
			c.lastIgnored = ignoredHosts
		}
		return err
	}

	return nil
}

func (c *Client) Sync(activeHosts map[string]bool, ignoredHosts map[string]bool, targetIP string, cleanup bool) error {
	activeByZone := make(map[string]map[string]bool)
	ignoredByZone := make(map[string]map[string]bool)
	zonesToSync := make(map[string]bool)

	if cleanup {
		for _, zoneID := range c.zoneMap {
			zonesToSync[zoneID] = true
		}
	}

	bucketHosts := func(hosts map[string]bool, targetBucket map[string]map[string]bool) {
		for host := range hosts {
			matched := false
			for zoneName, zoneID := range c.zoneMap {
				if host == zoneName || strings.HasSuffix(host, "."+zoneName) {
					if targetBucket[zoneID] == nil {
						targetBucket[zoneID] = make(map[string]bool)
					}
					targetBucket[zoneID][host] = true
					zonesToSync[zoneID] = true
					matched = true
					break
				}
			}
			if !matched {
				slog.Warn("Skipping host: no matching NetBird zone found", "host", host)
			}
		}
	}

	bucketHosts(activeHosts, activeByZone)
	bucketHosts(ignoredHosts, ignoredByZone)

	for zoneID := range zonesToSync {
		if err := c.syncZone(zoneID, activeByZone[zoneID], ignoredByZone[zoneID], targetIP, cleanup); err != nil {
			slog.Error("Failed to sync NetBird zone", "zone_id", zoneID, "error", err)
		}
	}

	return nil
}

func (c *Client) syncZone(zoneID string, activeHosts map[string]bool, ignoredHosts map[string]bool, targetIP string, cleanup bool) error {
	url := fmt.Sprintf("%s/dns/zones/%s/records", c.nbCfg.APIURL, zoneID)
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Add("Authorization", "Token "+c.nbCfg.Token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			slog.Debug("failed to close response body", "error", closeErr)
		}
	}()

	var currentRecords []Record
	if err := json.NewDecoder(resp.Body).Decode(&currentRecords); err != nil {
		return err
	}

	for host := range activeHosts {
		exists := false
		for _, rec := range currentRecords {
			if rec.Name == host {
				exists = true
				if rec.Content != targetIP {
					c.upsertRecord(http.MethodPut, rec.ID, host, targetIP, zoneID)
				}
				break
			}
		}
		if !exists {
			c.upsertRecord(http.MethodPost, "", host, targetIP, zoneID)
		}
	}

	if cleanup {
		for _, rec := range currentRecords {
			if !activeHosts[rec.Name] && !ignoredHosts[rec.Name] {
				if rec.Content == targetIP && rec.Type == "A" {
					c.deleteRecord(rec.ID, rec.Name, zoneID)
				}
			}
		}
	}

	return nil
}

// --- Helpers ---

func (c *Client) upsertRecord(method, recordID, host, ip, zoneID string) {
	action := "create NetBird record"
	if method == http.MethodPut {
		action = "update NetBird record"
	}

	_ = c.exec.Run(action, func() error {
		rec := Record{Name: host, Type: "A", Content: ip, TTL: 300}
		body, _ := json.Marshal(rec)

		url := fmt.Sprintf("%s/dns/zones/%s/records", c.nbCfg.APIURL, zoneID)
		if method == http.MethodPut {
			url = fmt.Sprintf("%s/%s", url, recordID)
		}

		req, _ := http.NewRequest(method, url, bytes.NewBuffer(body))
		req.Header.Add("Authorization", "Token "+c.nbCfg.Token)
		req.Header.Add("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := resp.Body.Close(); closeErr != nil {
				slog.Debug("failed to close response body", "error", closeErr)
			}
		}()

		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("API returned status %d", resp.StatusCode)
		}

		return nil
	}, "host", host, "target", ip)
}

func (c *Client) deleteRecord(recordID, host, zoneID string) {
	_ = c.exec.Run("delete NetBird record", func() error {
		url := fmt.Sprintf("%s/dns/zones/%s/records/%s", c.nbCfg.APIURL, zoneID, recordID)
		req, _ := http.NewRequest(http.MethodDelete, url, nil)
		req.Header.Add("Authorization", "Token "+c.nbCfg.Token)

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := resp.Body.Close(); closeErr != nil {
				slog.Debug("failed to close response body", "error", closeErr)
			}
		}()

		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("API returned status %d", resp.StatusCode)
		}

		return nil
	}, "host", host)
}
