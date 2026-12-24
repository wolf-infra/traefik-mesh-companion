package kuma

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/breml/go-uptime-kuma-client/statuspage"
	"github.com/wolf-361/traefik-mesh-companion/internal/config"
)

type StatusPageManager struct {
	client kumaAPI
	cfg    *Config
	// mu serializes page updates: the coordinator and the watcher both update pages, and
	// Kuma's save replaces the whole page, so concurrent read-modify-saves overwrite each other.
	mu sync.Mutex
}

func NewStatusPageManager(client kumaAPI, cfg *Config) *StatusPageManager {
	return &StatusPageManager{client: client, cfg: cfg}
}

// ProcessStatusPages handles the "Clean URL" logic and monitor attachment, and reports whether
// it saved a change. A page that fails does not stop the others; their errors are joined.
func (m *StatusPageManager) ProcessStatusPages(ctx context.Context, monitorID int64, monitorName string, svcHosts []string, labels map[string]string) (bool, error) {
	// Clients send this resolved ("true"/"false"); a 1.x client sends its raw service label.
	if raw := labels["mesh.kuma.hide_status"]; raw != "" {
		hidden, err := config.ParseBool(raw)
		if err != nil {
			slog.Warn("Ignoring label: not a boolean (expected true/false, 1/0 or t/f)",
				"monitor", monitorName, "label", "mesh.kuma.hide_status", "value", raw)
		}
		if hidden {
			return false, nil
		}
	}

	changed := false
	var errs []error
	for pageSlug, targetGroupName := range m.getPagesFromLabels(labels) {
		saved, err := m.updatePage(ctx, pageSlug, func(page *statuspage.StatusPage) bool {
			return attachToGroup(page, monitorID, targetGroupName)
		})
		changed = changed || saved
		if err != nil {
			errs = append(errs, fmt.Errorf("updating status page %q layout: %w", pageSlug, err))
		}
	}
	return changed, errors.Join(errs...)
}

// SyncState enforces the global status page's domain mapping
func (m *StatusPageManager) SyncState(ctx context.Context) error {
	slug, domain := m.cfg.GlobalStatusPageSlug, m.cfg.GlobalStatusPageDomain
	if slug == "" || slug == "none" || domain == "" {
		return nil
	}
	return m.BindDomain(ctx, slug, domain)
}

func (m *StatusPageManager) ensurePage(ctx context.Context, slug string) (*statuspage.StatusPage, error) {
	page, err := m.client.GetStatusPage(ctx, slug)
	if err != nil {
		title := formatTitleFromSlug(slug)
		slog.Info("Creating missing status page", "slug", slug, "title", title)
		if err := m.client.AddStatusPage(ctx, title, slug); err != nil {
			return nil, err
		}
		return m.client.GetStatusPage(ctx, slug)
	}
	return page, nil
}

// updatePage creates the page if missing, applies edit to its current state in Kuma and saves
// it if edit reports a change, reporting whether it saved. Saving replaces the whole page (Kuma deletes every group not in
// the list), so the page and its groups are read fresh, under m.mu, right before each save.
func (m *StatusPageManager) updatePage(ctx context.Context, slug string, edit func(*statuspage.StatusPage) bool) (bool, error) {

	m.mu.Lock()
	defer m.mu.Unlock()

	page, err := m.ensurePage(ctx, slug)
	if err != nil {
		return false, err
	}
	// GetStatusPage never returns groups: read them separately, or don't save at all.
	groups, err := m.client.GetStatusPageGroups(ctx, slug)
	if err != nil {
		return false, fmt.Errorf("current groups unknown, saving would wipe them: %w", err)
	}
	page.PublicGroupList = groups

	if !edit(page) {
		return false, nil
	}
	if _, err := m.client.SaveStatusPage(ctx, page); err != nil {
		return false, err
	}
	return true, nil
}

// BindDomain attaches a domain to a status page, creating the page if missing
func (m *StatusPageManager) BindDomain(ctx context.Context, slug string, domain string) error {
	// Safety: Strip protocol if user accidentally included it in env
	cleanHost := strings.TrimPrefix(strings.TrimPrefix(domain, "https://"), "http://")

	_, err := m.updatePage(ctx, slug, func(page *statuspage.StatusPage) bool {
		if slices.Contains(page.DomainNameList, cleanHost) {
			return false
		}
		slog.Info("Enforcing domain mapping", "slug", slug, "domain", cleanHost)
		page.DomainNameList = append(page.DomainNameList, cleanHost)
		return true
	})
	return err
}

// attachToGroup moves the monitor into groupName on the page, reporting whether it changed.
func attachToGroup(page *statuspage.StatusPage, monitorID int64, groupName string) bool {
	changed := false
	targetIdx := -1

	// Find target index and PRUNE monitor from all other groups
	for i := range page.PublicGroupList {
		group := &page.PublicGroupList[i]

		if strings.EqualFold(group.Name, groupName) {
			targetIdx = i
			continue
		}

		// Remove monitor if it exists in a different group
		for j, mon := range group.MonitorList {
			if mon.ID == monitorID {
				group.MonitorList = append(group.MonitorList[:j], group.MonitorList[j+1:]...)
				changed = true
				break
			}
		}
	}

	// Create group if it doesn't exist
	if targetIdx == -1 {
		page.PublicGroupList = append(page.PublicGroupList, statuspage.PublicGroup{
			Name:   groupName,
			Weight: len(page.PublicGroupList) + 1,
		})
		targetIdx = len(page.PublicGroupList) - 1
		changed = true
	}

	// Add to target group if not already there
	existsInTarget := false
	for _, mon := range page.PublicGroupList[targetIdx].MonitorList {
		if mon.ID == monitorID {
			existsInTarget = true
			break
		}
	}

	if !existsInTarget {
		page.PublicGroupList[targetIdx].MonitorList = append(page.PublicGroupList[targetIdx].MonitorList, statuspage.PublicMonitor{ID: monitorID})
		changed = true
	}

	return changed
}

func (m *StatusPageManager) getPagesFromLabels(labels map[string]string) map[string]string {
	pages := make(map[string]string)

	// Fallback group if none is specified
	defaultGroup := "Services"
	if val, ok := labels["mesh.kuma.group"]; ok && val != "" {
		defaultGroup = strings.TrimSpace(val)
	}

	//  Add the Global Page (using the default group)
	if m.cfg.GlobalStatusPageSlug != "" && m.cfg.GlobalStatusPageSlug != "none" {
		pages[m.cfg.GlobalStatusPageSlug] = defaultGroup
	}

	// Parse specific pages (Format: "slug:Group Name" or just "slug")
	if val, ok := labels["mesh.kuma.pages"]; ok {
		for _, p := range strings.Split(val, ",") {
			clean := strings.TrimSpace(p)
			if clean == "" {
				continue
			}

			// Check for the colon separator
			parts := strings.SplitN(clean, ":", 2)
			slug := strings.TrimSpace(parts[0])

			if len(parts) == 2 {
				// They specified a group for this specific page!
				pages[slug] = strings.TrimSpace(parts[1])
			} else {
				// No specific group, use the default
				pages[slug] = defaultGroup
			}
		}
	}
	return pages
}
