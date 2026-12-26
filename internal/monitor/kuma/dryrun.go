package kuma

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/statuspage"
	"github.com/breml/go-uptime-kuma-client/tag"
)

// dryRunKuma is the connection in dry run: reads go to Kuma, every write is logged instead.
// Status pages it would have created or saved are kept in memory and read back from there,
// so later cycles see their own would-be changes and neither fail on a page that does not
// exist nor log the same change again.
type dryRunKuma struct {
	kumaAPI
	mu    sync.Mutex
	pages map[string]*statuspage.StatusPage
}

var _ kumaAPI = (*dryRunKuma)(nil)

func newDryRunKuma(api kumaAPI) *dryRunKuma {
	return &dryRunKuma{kumaAPI: api, pages: map[string]*statuspage.StatusPage{}}
}

// CreateMonitor returns ID 0: there is no monitor to tag or attach.
func (d *dryRunKuma) CreateMonitor(_ context.Context, mon monitor.Monitor) (int64, error) {
	h, ok := mon.(*monitor.HTTP) // the only type Meshpost creates
	if !ok {
		h = &monitor.HTTP{}
	}
	slog.Info("[DRY RUN] Would create Uptime Kuma monitor", "name", h.Name, "url", h.URL)
	return 0, nil
}

// CreateTag returns ID 0, which TagManager caches and never attaches.
func (d *dryRunKuma) CreateTag(_ context.Context, t tag.Tag) (int64, error) {
	slog.Info("[DRY RUN] Would create Uptime Kuma tag", "tag", t.Name, "color", t.Color)
	return 0, nil
}

func (d *dryRunKuma) AddMonitorTag(_ context.Context, tagID, monitorID int64, value string) (*tag.MonitorTag, error) {
	slog.Info("[DRY RUN] Would attach Uptime Kuma tag", "tag_id", tagID, "monitor_id", monitorID)
	return &tag.MonitorTag{TagID: tagID, MonitorID: monitorID, Value: value}, nil
}

func (d *dryRunKuma) AddStatusPage(_ context.Context, title, slug string) error {
	slog.Info("[DRY RUN] Would create status page", "slug", slug, "title", title)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pages[slug] = &statuspage.StatusPage{Slug: slug, Title: title}
	return nil
}

func (d *dryRunKuma) SaveStatusPage(_ context.Context, sp *statuspage.StatusPage) ([]statuspage.PublicGroup, error) {
	slog.Info("[DRY RUN] Would save status page", "slug", sp.Slug, "domains", sp.DomainNameList, "groups", len(sp.PublicGroupList))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pages[sp.Slug] = clonePage(sp)
	return clonePage(sp).PublicGroupList, nil
}

func (d *dryRunKuma) GetStatusPage(ctx context.Context, slug string) (*statuspage.StatusPage, error) {
	d.mu.Lock()
	p, ok := d.pages[slug]
	d.mu.Unlock()
	if !ok {
		return d.kumaAPI.GetStatusPage(ctx, slug)
	}
	c := clonePage(p)
	c.PublicGroupList = nil // like Kuma: groups only come from GetStatusPageGroups
	return c, nil
}

func (d *dryRunKuma) GetStatusPageGroups(ctx context.Context, slug string) ([]statuspage.PublicGroup, error) {
	d.mu.Lock()
	p, ok := d.pages[slug]
	d.mu.Unlock()
	if !ok {
		return d.kumaAPI.GetStatusPageGroups(ctx, slug)
	}
	return clonePage(p).PublicGroupList, nil
}

// clonePage deep-copies the parts of a page Meshpost edits.
func clonePage(p *statuspage.StatusPage) *statuspage.StatusPage {
	c := *p
	c.DomainNameList = slices.Clone(p.DomainNameList)
	c.PublicGroupList = nil
	for _, g := range p.PublicGroupList {
		g.MonitorList = slices.Clone(g.MonitorList)
		c.PublicGroupList = append(c.PublicGroupList, g)
	}
	return &c
}

// freshKuma stands in, in dry run, for the empty Kuma that KUMA_AUTOSETUP would have set up, so
// dry run still previews every monitor, tag and status page. connect wraps it in dryRunKuma like
// any connection, so its writes are never called.
type freshKuma struct{}

var _ kumaAPI = freshKuma{}

func (freshKuma) GetMonitors(context.Context) ([]monitor.Base, error)           { return nil, nil }
func (freshKuma) CreateMonitor(context.Context, monitor.Monitor) (int64, error) { return 0, nil }
func (freshKuma) GetTags(context.Context) ([]tag.Tag, error)                    { return nil, nil }
func (freshKuma) CreateTag(context.Context, tag.Tag) (int64, error)             { return 0, nil }
func (freshKuma) AddMonitorTag(context.Context, int64, int64, string) (*tag.MonitorTag, error) {
	return &tag.MonitorTag{}, nil
}
func (freshKuma) GetStatusPages(context.Context) (map[int64]statuspage.StatusPage, error) {
	return map[int64]statuspage.StatusPage{}, nil
}
func (freshKuma) GetStatusPage(_ context.Context, slug string) (*statuspage.StatusPage, error) {
	return nil, fmt.Errorf("status page %q not found", slug)
}
func (freshKuma) AddStatusPage(context.Context, string, string) error { return nil }
func (freshKuma) SaveStatusPage(context.Context, *statuspage.StatusPage) ([]statuspage.PublicGroup, error) {
	return nil, nil
}
func (freshKuma) GetStatusPageGroups(context.Context, string) ([]statuspage.PublicGroup, error) {
	return nil, nil
}
func (freshKuma) Disconnect() error { return nil }
