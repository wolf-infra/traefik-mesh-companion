package kuma

import (
	"context"
	"reflect"
	"testing"

	"github.com/breml/go-uptime-kuma-client/statuspage"
)

func TestGetPagesFromLabels(t *testing.T) {
	// Create a dummy manager just to test the pure function
	m := &StatusPageManager{
		cfg: &Config{GlobalStatusPageSlug: "global-dashboard"},
	}

	tests := []struct {
		name     string
		labels   map[string]string
		expected map[string]string
	}{
		{
			name:   "No labels, only global page",
			labels: map[string]string{},
			expected: map[string]string{
				"global-dashboard": "Services", // Default group
			},
		},
		{
			name: "Specific global group override",
			labels: map[string]string{
				"mesh.kuma.group": "Infrastructure",
			},
			expected: map[string]string{
				"global-dashboard": "Infrastructure",
			},
		},
		{
			name: "Multiple pages with and without specific groups",
			labels: map[string]string{
				"mesh.kuma.pages": "public-api: Public Services, internal-tools, secret-dashboard: Hidden Group",
				"mesh.kuma.group": "Default Apps", // Baseline group
			},
			expected: map[string]string{
				"global-dashboard": "Default Apps",
				"public-api":       "Public Services",
				"internal-tools":   "Default Apps",
				"secret-dashboard": "Hidden Group",
			},
		},
		{
			name: "Messy spacing in labels",
			labels: map[string]string{
				"mesh.kuma.pages": "  messy-slug : Weird Group  ,   clean-slug  ",
			},
			expected: map[string]string{
				"global-dashboard": "Services",
				"messy-slug":       "Weird Group",
				"clean-slug":       "Services",
			},
		},
	}

	tests = append(tests, []struct {
		name     string
		labels   map[string]string
		expected map[string]string
	}{
		{
			name:     "empty entries are skipped",
			labels:   map[string]string{"mesh.kuma.pages": " , ,ops"},
			expected: map[string]string{"global-dashboard": "Services", "ops": "Services"},
		},
		{
			name:     "a page listed twice keeps the last group",
			labels:   map[string]string{"mesh.kuma.pages": "ops:A, ops:B"},
			expected: map[string]string{"global-dashboard": "Services", "ops": "B"},
		},
		{
			name:     "an empty group label falls back to Services",
			labels:   map[string]string{"mesh.kuma.group": ""},
			expected: map[string]string{"global-dashboard": "Services"},
		},
	}...)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual := m.getPagesFromLabels(tt.labels)
			if !reflect.DeepEqual(actual, tt.expected) {
				t.Errorf("\nExpected: %v\nGot: %v", tt.expected, actual)
			}
		})
	}
}

func TestGetPagesWithoutGlobalPage(t *testing.T) {
	for _, slug := range []string{"", "none"} {
		m := &StatusPageManager{cfg: &Config{GlobalStatusPageSlug: slug}}
		if got := m.getPagesFromLabels(map[string]string{}); len(got) != 0 {
			t.Errorf("global slug %q: pages = %v, want none", slug, got)
		}
		got := m.getPagesFromLabels(map[string]string{"mesh.kuma.pages": "ops"})
		if !reflect.DeepEqual(got, map[string]string{"ops": "Services"}) {
			t.Errorf("global slug %q: pages = %v", slug, got)
		}
	}
}

func newPages(f *fakeKuma, global, domain string) *StatusPageManager {
	return NewStatusPageManager(f, &Config{GlobalStatusPageSlug: global, GlobalStatusPageDomain: domain})
}

func TestStatusPageSyncState(t *testing.T) {
	t.Run("caches groups and maps the global domain once", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Services", 1))
		f.addPage("ops")
		m := newPages(f, "home", "https://status.example.com")
		for range 2 {
			if err := m.SyncState(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.domains("home"), []string{"status.example.com"}; !reflect.DeepEqual(got, want) {
			t.Errorf("domains = %v, want %v (no duplicate for an https:// value)", got, want)
		}
		if got, want := f.layout("home"), []string{"Services: 1"}; !reflect.DeepEqual(got, want) {
			t.Errorf("groups were lost while mapping the domain: %v", got)
		}
		if len(m.pageGroupsCache) != 2 {
			t.Errorf("cache = %v", m.pageGroupsCache)
		}
	})

	t.Run("without a global domain nothing is saved", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home")
		m := newPages(f, "home", "")
		_ = m.SyncState(context.Background())
		if f.countCalls("SaveStatusPage") != 0 {
			t.Error("unexpected save")
		}
	})

	t.Run("listing pages fails", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["GetStatusPages"] = errInjected
		if err := newPages(f, "home", "").SyncState(context.Background()); err == nil {
			t.Error("SyncState() = nil, want error")
		}
	})

	t.Run("a page that cannot be read is skipped", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("broken")
		f.addPage("ok")
		f.fail["GetStatusPage:broken"] = errInjected
		m := newPages(f, "", "")
		if err := m.SyncState(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, ok := m.pageGroupsCache["broken"]; ok {
			t.Error("unreadable page should not be cached")
		}
		if _, ok := m.pageGroupsCache["ok"]; !ok {
			t.Error("readable page should be cached")
		}
	})
}

func TestEnsurePage(t *testing.T) {
	t.Run("existing page", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home")
		p, err := newPages(f, "", "").ensurePage(context.Background(), "home")
		if err != nil || p.Slug != "home" || f.countCalls("AddStatusPage") != 0 {
			t.Errorf("ensurePage() = %+v, %v", p, err)
		}
	})
	t.Run("missing page is created with a title from its slug", func(t *testing.T) {
		f := newFakeKuma()
		p, err := newPages(f, "", "").ensurePage(context.Background(), "home-lab")
		if err != nil || p == nil || p.Title != "Home Lab" {
			t.Errorf("ensurePage() = %+v, %v", p, err)
		}
	})
	t.Run("creation fails", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["AddStatusPage"] = errInjected
		if p, err := newPages(f, "", "").ensurePage(context.Background(), "x"); err == nil || p != nil {
			t.Errorf("ensurePage() = %+v, %v; want error", p, err)
		}
	})
}

func TestBindDomain(t *testing.T) {
	t.Run("creates the page and maps the domain once", func(t *testing.T) {
		f := newFakeKuma()
		m := newPages(f, "", "")
		for range 2 {
			if err := m.BindDomain(context.Background(), "public", "status.example.com"); err != nil {
				t.Fatal(err)
			}
		}
		if got, want := f.domains("public"), []string{"status.example.com"}; !reflect.DeepEqual(got, want) {
			t.Errorf("domains = %v, want %v", got, want)
		}
		if f.countCalls("SaveStatusPage") != 1 {
			t.Errorf("saves = %d, want 1", f.countCalls("SaveStatusPage"))
		}
	})
	t.Run("keeps existing domains", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("public")
		f.pages["public"].DomainNameList = []string{"old.example.com"}
		if err := newPages(f, "", "").BindDomain(context.Background(), "public", "http://new.example.com"); err != nil {
			t.Fatal(err)
		}
		if got, want := f.domains("public"), []string{"old.example.com", "new.example.com"}; !reflect.DeepEqual(got, want) {
			t.Errorf("domains = %v, want %v", got, want)
		}
	})
	t.Run("page cannot be created", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["AddStatusPage"] = errInjected
		if err := newPages(f, "", "").BindDomain(context.Background(), "public", "x.example.com"); err == nil {
			t.Error("BindDomain() = nil, want error")
		}
	})
	t.Run("a failed save is logged, not fatal", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("public")
		f.fail["SaveStatusPage"] = errInjected
		if err := newPages(f, "", "").BindDomain(context.Background(), "public", "x.example.com"); err != nil {
			t.Errorf("BindDomain() = %v", err)
		}
	})
}

func TestProcessStatusPages(t *testing.T) {
	tests := []struct {
		name       string
		existing   []statuspage.PublicGroup
		labels     map[string]string
		monitorID  int64
		wantLayout []string
		wantSaves  int
	}{
		{
			name:       "adds the monitor to a new default group",
			monitorID:  5,
			wantLayout: []string{"Services: 5"},
			wantSaves:  1,
		},
		{
			name:       "adds to an existing group, matched case-insensitively",
			existing:   []statuspage.PublicGroup{groupOf("Services", 1)},
			labels:     map[string]string{"mesh.kuma.group": "services"},
			monitorID:  5,
			wantLayout: []string{"Services: 1 5"},
			wantSaves:  1,
		},
		{
			name:       "already in place: no save",
			existing:   []statuspage.PublicGroup{groupOf("Services", 5)},
			monitorID:  5,
			wantLayout: []string{"Services: 5"},
		},
		{
			name:       "moves the monitor out of its old group",
			existing:   []statuspage.PublicGroup{groupOf("Old", 1, 5, 2), groupOf("Apps")},
			labels:     map[string]string{"mesh.kuma.group": "Apps"},
			monitorID:  5,
			wantLayout: []string{"Old: 1 2", "Apps: 5"},
			wantSaves:  1,
		},
		{
			name:       "hide_status skips status pages entirely",
			existing:   []statuspage.PublicGroup{groupOf("Services", 1)},
			labels:     map[string]string{"mesh.kuma.hide_status": "TRUE"},
			monitorID:  5,
			wantLayout: []string{"Services: 1"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeKuma()
			f.addPage("home", tc.existing...)
			m := newPages(f, "home", "")
			_ = m.SyncState(context.Background())
			f.takeCalls()
			m.ProcessStatusPages(context.Background(), tc.monitorID, "mon", nil, tc.labels)
			if got := f.layout("home"); !reflect.DeepEqual(got, tc.wantLayout) {
				t.Errorf("layout = %v, want %v", got, tc.wantLayout)
			}
			if got := f.countCalls("SaveStatusPage"); got != tc.wantSaves {
				t.Errorf("saves = %d, want %d", got, tc.wantSaves)
			}
		})
	}

	t.Run("creates pages listed in labels", func(t *testing.T) {
		f := newFakeKuma()
		m := newPages(f, "none", "")
		m.ProcessStatusPages(context.Background(), 5, "mon", nil, map[string]string{"mesh.kuma.pages": "ops:Infra"})
		if got, want := f.layout("ops"), []string{"Infra: 5"}; !reflect.DeepEqual(got, want) {
			t.Errorf("layout = %v, want %v", got, want)
		}
	})

	t.Run("a page that cannot be created is skipped", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["AddStatusPage"] = errInjected
		m := newPages(f, "none", "")
		m.ProcessStatusPages(context.Background(), 5, "mon", nil, map[string]string{"mesh.kuma.pages": "ops"})
		if f.countCalls("SaveStatusPage") != 0 {
			t.Error("nothing should be saved")
		}
	})

	t.Run("a failed save leaves the cache untouched so the next run retries", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Services", 1))
		m := newPages(f, "home", "")
		_ = m.SyncState(context.Background())
		f.fail["SaveStatusPage"] = errInjected
		m.ProcessStatusPages(context.Background(), 5, "mon", nil, nil)
		delete(f.fail, "SaveStatusPage")
		m.ProcessStatusPages(context.Background(), 5, "mon", nil, nil)
		if got, want := f.layout("home"), []string{"Services: 1 5"}; !reflect.DeepEqual(got, want) {
			t.Errorf("layout = %v, want %v", got, want)
		}
	})
}

func TestUnknownGroupsAreNeverWiped(t *testing.T) {
	// If the current groups cannot be read, saving would replace them with only ours.
	t.Run("attaching a monitor", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Existing", 1))
		f.fail["GetStatusPageGroups"] = errInjected
		m := newPages(f, "home", "")
		m.ProcessStatusPages(context.Background(), 5, "mon", nil, nil)
		if f.countCalls("SaveStatusPage") != 0 {
			t.Error("saved a page whose groups were unknown")
		}
		if got := f.layout("home"); !reflect.DeepEqual(got, []string{"Existing: 1"}) {
			t.Errorf("layout = %v", got)
		}
	})
	t.Run("mapping a domain", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Existing", 1))
		f.fail["GetStatusPageGroups"] = errInjected
		if err := newPages(f, "", "").BindDomain(context.Background(), "home", "status.example.com"); err != nil {
			t.Fatal(err)
		}
		if f.countCalls("SaveStatusPage") != 0 {
			t.Error("saved a page whose groups were unknown")
		}
	})
	t.Run("sync state skips the cache for unreadable groups", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Existing", 1))
		f.fail["GetStatusPageGroups"] = errInjected
		m := newPages(f, "", "")
		if err := m.SyncState(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, cached := m.pageGroupsCache["home"]; cached {
			t.Error("unreadable groups must not be cached as empty")
		}
	})
	t.Run("groups are read once, then served from the cache", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Existing", 1))
		m := newPages(f, "home", "")
		m.ProcessStatusPages(context.Background(), 5, "mon", nil, nil)
		m.ProcessStatusPages(context.Background(), 6, "mon", nil, nil)
		if got := f.countCalls("GetStatusPageGroups"); got != 1 {
			t.Errorf("GetStatusPageGroups calls = %d, want 1", got)
		}
		if got, want := f.layout("home"), []string{"Existing: 1", "Services: 5 6"}; !reflect.DeepEqual(got, want) {
			t.Errorf("layout = %v, want %v", got, want)
		}
	})
}
