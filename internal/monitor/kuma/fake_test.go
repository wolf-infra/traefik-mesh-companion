package kuma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/statuspage"
	"github.com/breml/go-uptime-kuma-client/tag"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

var errInjected = errors.New("injected failure")

// fakeKuma is an in-memory Uptime Kuma implementing kumaAPI.
type fakeKuma struct {
	mu          sync.Mutex
	monitors    map[int64]monitor.HTTP
	tags        map[string]tag.Tag
	monitorTags map[int64][]int64 // monitor ID -> tag IDs
	pages       map[string]*statuspage.StatusPage
	fail        map[string]error // method name -> error to return
	failAttach  map[int64]error  // tag ID -> AddMonitorTag error
	calls       []string
	nextID      int64
}

func newFakeKuma() *fakeKuma {
	return &fakeKuma{
		monitors:    map[int64]monitor.HTTP{},
		tags:        map[string]tag.Tag{},
		monitorTags: map[int64][]int64{},
		pages:       map[string]*statuspage.StatusPage{},
		fail:        map[string]error{},
		failAttach:  map[int64]error{},
		nextID:      100,
	}
}

func (f *fakeKuma) record(call string) error {
	f.calls = append(f.calls, call)
	return f.fail[call]
}

func (f *fakeKuma) id() int64 { f.nextID++; return f.nextID }

func (f *fakeKuma) GetMonitors(context.Context) ([]monitor.Base, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("GetMonitors"); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(f.monitors))
	for id := range f.monitors {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []monitor.Base
	for _, id := range ids {
		// The server's JSON carries tags, which monitor.HTTP's MarshalJSON leaves out.
		var fields map[string]any
		raw, _ := json.Marshal(f.monitors[id])
		_ = json.Unmarshal(raw, &fields)
		var tags []tag.MonitorTag
		for _, tid := range f.monitorTags[id] {
			tags = append(tags, tag.MonitorTag{TagID: tid, MonitorID: id})
		}
		fields["tags"] = tags
		raw, _ = json.Marshal(fields)
		var b monitor.Base
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func (f *fakeKuma) CreateMonitor(_ context.Context, mon monitor.Monitor) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("CreateMonitor"); err != nil {
		return 0, err
	}
	http, ok := mon.(*monitor.HTTP)
	if !ok {
		return 0, fmt.Errorf("fake only supports HTTP monitors, got %T", mon)
	}
	h := *http
	h.ID = f.id()
	f.monitors[h.ID] = h
	return h.ID, nil
}

func (f *fakeKuma) GetTags(context.Context) ([]tag.Tag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("GetTags"); err != nil {
		return nil, err
	}
	var out []tag.Tag
	for _, t := range f.tags {
		out = append(out, t)
	}
	return out, nil
}

func (f *fakeKuma) CreateTag(_ context.Context, t tag.Tag) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("CreateTag"); err != nil {
		return 0, err
	}
	if _, exists := f.tags[t.Name]; exists {
		return 0, errors.New("SQLITE_CONSTRAINT: UNIQUE constraint failed: tag.name")
	}
	t.ID = f.id()
	f.tags[t.Name] = t
	return t.ID, nil
}

func (f *fakeKuma) AddMonitorTag(_ context.Context, tagID, monitorID int64, _ string) (*tag.MonitorTag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("AddMonitorTag"); err != nil {
		return nil, err
	}
	if err := f.failAttach[tagID]; err != nil {
		return nil, err
	}
	if slices.Contains(f.monitorTags[monitorID], tagID) {
		return nil, errors.New("UNIQUE constraint failed: monitor_tag")
	}
	f.monitorTags[monitorID] = append(f.monitorTags[monitorID], tagID)
	return &tag.MonitorTag{TagID: tagID, MonitorID: monitorID}, nil
}

func (f *fakeKuma) GetStatusPages(context.Context) (map[int64]statuspage.StatusPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("GetStatusPages"); err != nil {
		return nil, err
	}
	out := map[int64]statuspage.StatusPage{}
	for _, p := range f.pages {
		out[p.ID] = statuspage.StatusPage{ID: p.ID, Slug: p.Slug, Title: p.Title}
	}
	return out, nil
}

func (f *fakeKuma) GetStatusPage(_ context.Context, slug string) (*statuspage.StatusPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("GetStatusPage"); err != nil {
		return nil, err
	}
	if err := f.fail["GetStatusPage:"+slug]; err != nil {
		return nil, err
	}
	p, ok := f.pages[slug]
	if !ok {
		return nil, fmt.Errorf("status page %q not found", slug)
	}
	c := clonePage(p)
	c.PublicGroupList = nil // like the real server: groups are only on the public HTTP API
	return c, nil
}

func (f *fakeKuma) GetStatusPageGroups(_ context.Context, slug string) ([]statuspage.PublicGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("GetStatusPageGroups"); err != nil {
		return nil, err
	}
	p, ok := f.pages[slug]
	if !ok {
		return nil, fmt.Errorf("status page %q: HTTP 404", slug)
	}
	return clonePage(p).PublicGroupList, nil
}

func (f *fakeKuma) AddStatusPage(_ context.Context, title, slug string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("AddStatusPage"); err != nil {
		return err
	}
	f.pages[slug] = &statuspage.StatusPage{ID: f.id(), Slug: slug, Title: title}
	return nil
}

func (f *fakeKuma) SaveStatusPage(_ context.Context, sp *statuspage.StatusPage) ([]statuspage.PublicGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("SaveStatusPage"); err != nil {
		return nil, err
	}
	// Like the real server: a group ID must belong to this page; groups without an ID are
	// created; groups left out of the list are deleted.
	existing := map[int64]bool{}
	if old, ok := f.pages[sp.Slug]; ok {
		for _, g := range old.PublicGroupList {
			existing[g.ID] = true
		}
	}
	saved := clonePage(sp)
	for i := range saved.PublicGroupList {
		g := &saved.PublicGroupList[i]
		if g.ID == 0 {
			g.ID = f.id()
		} else if !existing[g.ID] {
			return nil, fmt.Errorf("TypeError: Cannot set properties of null (setting 'status_page_id')")
		}
	}
	f.pages[sp.Slug] = saved
	return clonePage(saved).PublicGroupList, nil
}

func (f *fakeKuma) Disconnect() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.record("Disconnect")
}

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

// --- helpers for assertions ---

func (f *fakeKuma) takeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func (f *fakeKuma) countCalls(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}
	return n
}

// monitorNames returns "name -> url" for every monitor, sorted.
func (f *fakeKuma) monitorNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.monitors {
		out = append(out, m.Name+" -> "+m.URL)
	}
	sort.Strings(out)
	return out
}

// layout returns "group: id,id" for each group on a page.
func (f *fakeKuma) layout(slug string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.pages[slug]
	if !ok {
		return nil
	}
	var out []string
	for _, g := range p.PublicGroupList {
		s := g.Name + ":"
		for _, m := range g.MonitorList {
			s += fmt.Sprintf(" %d", m.ID)
		}
		out = append(out, s)
	}
	return out
}

func (f *fakeKuma) domains(slug string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.pages[slug]; ok {
		return slices.Clone(p.DomainNameList)
	}
	return nil
}

func (f *fakeKuma) addPage(slug string, groups ...statuspage.PublicGroup) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[slug] = &statuspage.StatusPage{ID: f.id(), Slug: slug, Title: slug, PublicGroupList: groups}
}

func (f *fakeKuma) addMonitor(name, url string, tagIDs ...int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.id()
	f.monitors[id] = monitor.HTTP{Base: monitor.Base{ID: id, Name: name}, HTTPDetails: monitor.HTTPDetails{URL: url}}
	f.monitorTags[id] = tagIDs
	return id
}

func baseConfig() *Config {
	return &Config{
		URL: "http://kuma", Username: "u", Password: "p",
		CoordinatorMode:            "server",
		CoordinatorPort:            "0",
		GlobalStatusPageSlug:       "none",
		DefaultInterval:            60,
		DefaultMaxRetries:          3,
		DefaultRetryInterval:       60,
		DefaultAcceptedStatusCodes: []string{"200-299"},
	}
}

// connectedClient returns a client already connected to f, with a local coordinator that the
// test drains synchronously via drain().
func connectedClient(t *testing.T, f *fakeKuma, cfg *Config, dryRun bool) *Client {
	t.Helper()
	c := &Client{
		cfg:           cfg,
		exec:          core.NewExecutor(dryRun),
		dial:          func(context.Context, string, string, string) (kumaAPI, error) { return f, nil },
		client:        f,
		statusManager: NewStatusPageManager(f, cfg),
		tagManager:    NewTagManager(f, cfg),
		tracked:       map[string]int64{},
	}
	c.coordinator = &Coordinator{cfg: cfg, statusManager: c.statusPages, lost: c.connectionLost, attachQueue: make(chan AttachPayload, 100), queued: map[int64]AttachPayload{}}
	return c
}

// drain processes every queued attach request synchronously.
func drain(c *Client) {
	for {
		select {
		case p := <-c.coordinator.attachQueue:
			c.coordinator.process(p)
		default:
			return
		}
	}
}

// waitFor polls cond until it holds or the test times out.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// deadConnection makes every call on f fail the way the library does once its connection
// dropped for good: ErrConnectionLost, with no reconnect of its own.
func deadConnection(f *fakeKuma) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range []string{"GetMonitors", "CreateMonitor", "GetTags", "CreateTag", "AddMonitorTag",
		"GetStatusPages", "GetStatusPage", "AddStatusPage", "SaveStatusPage", "GetStatusPageGroups"} {
		f.fail[m] = fmt.Errorf("%s: %w", strings.ToLower(m), kumaClient.ErrConnectionLost)
	}
}

func tagOf(id int64, name string) tag.Tag { return tag.Tag{ID: id, Name: name, Color: "#000000"} }

func groupOf(name string, monitorIDs ...int64) statuspage.PublicGroup {
	g := statuspage.PublicGroup{Name: name}
	for _, id := range monitorIDs {
		g.MonitorList = append(g.MonitorList, statuspage.PublicMonitor{ID: id})
	}
	return g
}

func itoa(id int64) string { return fmt.Sprint(id) }
