package kuma

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/breml/go-uptime-kuma-client/statuspage"
)

// In production the coordinator's processQueue goroutine runs ProcessStatusPages while the
// watcher goroutine runs Client.Process/doSync (BindDomain, SyncState) on the same manager.
// Run with -race: the cache map is shared without a lock.
func TestStatusPageCacheConcurrentAccess(t *testing.T) {
	f := newFakeKuma()
	f.addPage("home", groupOf("Services", 1))
	m := newPages(f, "home", "")
	ctx := context.Background()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // coordinator processQueue
		defer wg.Done()
		for i := range 50 {
			m.ProcessStatusPages(ctx, int64(10+i), "svc", nil, map[string]string{})
		}
	}()
	go func() { // watcher: lazy sync + domain binding
		defer wg.Done()
		for range 50 {
			_ = m.SyncState(ctx)
			_ = m.BindDomain(ctx, "ops", "ops.example.com")
		}
	}()
	wg.Wait()
}

// editInUI changes a page in Kuma behind TMC's back, like a user in the Kuma UI would.
func (f *fakeKuma) editInUI(slug string, edit func(p *statuspage.StatusPage)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	edit(f.pages[slug])
}

func TestStatusPageSaveKeepsChangesMadeOutsideTMC(t *testing.T) {
	ctx := context.Background()

	t.Run("group added in the UI after sync survives an attach", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Services", 1))
		m := newPages(f, "home", "")
		if err := m.SyncState(ctx); err != nil {
			t.Fatal(err)
		}
		f.editInUI("home", func(p *statuspage.StatusPage) {
			g := groupOf("Manual", 50)
			g.ID = 999
			p.PublicGroupList = append(p.PublicGroupList, g)
		})

		m.ProcessStatusPages(ctx, 2, "svc", nil, map[string]string{})

		if got := f.layout("home"); !slices.Contains(got, "Manual: 50") {
			t.Errorf("layout = %v, want the UI-added group \"Manual: 50\" kept", got)
		}
	})

	t.Run("monitor added in the UI after sync survives an attach", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Services", 1))
		m := newPages(f, "home", "")
		if err := m.SyncState(ctx); err != nil {
			t.Fatal(err)
		}
		f.editInUI("home", func(p *statuspage.StatusPage) {
			p.PublicGroupList[0].MonitorList = append(p.PublicGroupList[0].MonitorList, statuspage.PublicMonitor{ID: 50})
		})

		m.ProcessStatusPages(ctx, 2, "svc", nil, map[string]string{"mesh.kuma.group": "Other"})

		if got := f.layout("home"); !slices.Contains(got, "Services: 1 50") {
			t.Errorf("layout = %v, want \"Services: 1 50\" (UI-added monitor kept)", got)
		}
	})

	t.Run("client binding a domain keeps monitors the server attached since", func(t *testing.T) {
		f := newFakeKuma()
		f.addPage("home", groupOf("Services", 1))
		server := newPages(f, "home", "")
		client := newPages(f, "", "")
		if err := client.SyncState(ctx); err != nil { // client caches groups at startup
			t.Fatal(err)
		}

		server.ProcessStatusPages(ctx, 7, "svc", nil, map[string]string{})
		if got := f.layout("home"); !slices.Contains(got, "Services: 1 7") {
			t.Fatalf("setup: server attach failed: %v", got)
		}

		if err := client.BindDomain(ctx, "home", "status.example.com"); err != nil {
			t.Fatal(err)
		}

		if got := f.layout("home"); !slices.Contains(got, "Services: 1 7") {
			t.Errorf("layout = %v, want \"Services: 1 7\" (server's monitor kept)", got)
		}
	})
}
