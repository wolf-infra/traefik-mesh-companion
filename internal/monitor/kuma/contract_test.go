//go:build contract

package kuma

// Contract test against a real Uptime Kuma (the CI job starts the official container).
// It checks that the Socket.io calls TMC makes still behave the way fake_test.go assumes.
//
//	CONTRACT_KUMA_URL=http://127.0.0.1:3001 go test -tags contract -run Contract ./internal/monitor/kuma/

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/statuspage"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const (
	contractUser = "tmc-ci"
	contractPass = "tmc-ci-Passw0rd!"
)

func contractConfig(t *testing.T) *Config {
	t.Helper()
	url := os.Getenv("CONTRACT_KUMA_URL")
	if url == "" {
		t.Skip("CONTRACT_KUMA_URL not set")
	}
	cfg := baseConfig()
	cfg.URL, cfg.Username, cfg.Password = url, contractUser, contractPass
	cfg.AutoEnable = true
	cfg.DefaultTags = []string{"tmc-ci"}
	cfg.GlobalStatusPageSlug = "tmc-ci"
	cfg.CoordinatorMode = "client" // no coordinator URL: status pages are handled locally
	return cfg
}

// setupKuma creates the admin user on a fresh instance the way KUMA_AUTOSETUP does (a plain
// login once it exists). A fresh 2.x container first asks for its database, which the setup
// answers too.
func setupKuma(t *testing.T, cfg *Config) {
	t.Helper()
	old := connectTimeout
	connectTimeout = 90 * time.Second
	defer func() { connectTimeout = old }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	api, err := dialKumaAutosetup(ctx, cfg.URL, cfg.Username, cfg.Password)
	if err != nil {
		t.Fatalf("setting up Kuma: %v", err)
	}
	if conn, ok := api.(kumaConn); ok {
		_ = conn.Disconnect()
	}
}

// TestContractKumaAutosetup runs first, so in CI it meets a Kuma that was never set up
// (CONTRACT_KUMA_FRESH=true): the setup must run (straight away on a 2.x still asking for its
// database, after a failed plain login otherwise), and the next connection must be a single
// plain login.
func TestContractKumaAutosetup(t *testing.T) {
	cfg := contractConfig(t)
	var dials []int
	old := newKumaClient
	t.Cleanup(func() { newKumaClient = old })
	newKumaClient = func(ctx context.Context, url, u, p string, opts ...kumaClient.Option) (*kumaClient.Client, error) {
		dials = append(dials, len(opts))
		return old(ctx, url, u, p, opts...)
	}

	setupKuma(t, cfg)
	if os.Getenv("CONTRACT_KUMA_FRESH") == "true" && (len(dials) == 0 || dials[len(dials)-1] != 2) {
		t.Errorf("fresh Kuma: dials (options each) = %v, want the last one to be a setup (2)", dials)
	}

	dials = nil
	setupKuma(t, cfg)
	if !slices.Equal(dials, []int{1}) {
		t.Errorf("set-up Kuma: dials = %v, want one plain login [1]", dials)
	}
}

// connect builds a Client the way production does and waits for the background connection.
func connect(t *testing.T, cfg *Config) *Client {
	t.Helper()
	c := &Client{cfg: cfg, exec: core.NewExecutor(false), dial: dialKuma, tracked: map[string]int64{}}
	_ = c.ensureConnected()
	deadline := time.Now().Add(time.Minute)
	for c.ensureConnected() != nil {
		if time.Now().After(deadline) {
			t.Fatal("could not connect to Kuma within a minute")
		}
		time.Sleep(200 * time.Millisecond)
	}
	return c
}

func TestContractKuma(t *testing.T) {
	cfg := contractConfig(t)
	setupKuma(t, cfg)
	ctx := context.Background()

	host := "tmc-ci-" + time.Now().UTC().Format("20060102150405") + ".example.com"
	svc := svc("contract", map[string]string{
		"traefik.http.routers.web.rule": "Host(`" + host + "`)",
		"mesh.kuma.tags":                "contract:#123456",
		"mesh.kuma.group":               "Contract",
		"mesh.kuma.interval":            "120",
	})

	c := connect(t, cfg)
	if err := c.SyncState(); err != nil {
		t.Fatalf("SyncState: %v", err)
	}
	if err := c.Process([]core.Service{svc}); err != nil {
		t.Fatalf("Process: %v", err)
	}

	key := "https://" + host + "contract (web)"
	id, ok := c.tracked[key]
	if !ok || id == 0 {
		t.Fatalf("monitor not tracked after Process: %v", c.tracked)
	}

	t.Run("the monitor exists with our settings and tags", func(t *testing.T) {
		mons, err := c.client.GetMonitors(ctx)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(mons, func(m monitor.Base) bool { return m.ID == id })
		if i < 0 {
			t.Fatalf("monitor %d not returned by GetMonitors", id)
		}
		var h monitor.HTTP
		if err := mons[i].As(&h); err != nil {
			t.Fatalf("As(HTTP): %v", err)
		}
		if h.URL != "https://"+host || h.Name != "contract (web)" || h.Interval != 120 {
			t.Errorf("monitor = url %q name %q interval %d", h.URL, h.Name, h.Interval)
		}
		names := map[string]bool{}
		tags, err := c.client.GetTags(ctx)
		if err != nil {
			t.Fatal(err)
		}
		byID := map[int64]string{}
		for _, tg := range tags {
			byID[tg.ID] = tg.Name
		}
		for _, mt := range h.Tags {
			names[byID[mt.TagID]] = true
		}
		if !names["tmc-ci"] || !names["contract"] {
			t.Errorf("monitor tags = %v, want tmc-ci and contract", names)
		}
	})

	t.Run("the monitor lands on the global status page", func(t *testing.T) {
		deadline := time.Now().Add(30 * time.Second)
		for {
			groups, err := c.client.GetStatusPageGroups(ctx, "tmc-ci")
			for _, g := range groups {
				if g.Name == "Contract" && slices.ContainsFunc(g.MonitorList, func(m statuspage.PublicMonitor) bool { return m.ID == id }) {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("monitor %d not in group Contract on page tmc-ci: groups=%+v err=%v", id, groups, err)
			}
			time.Sleep(500 * time.Millisecond)
		}
	})

	t.Run("GetStatusPage still omits groups (TMC relies on GetStatusPageGroups)", func(t *testing.T) {
		page, err := c.client.GetStatusPage(ctx, "tmc-ci")
		if err != nil {
			t.Fatal(err)
		}
		if len(page.PublicGroupList) != 0 {
			t.Log("GetStatusPage now returns groups: GetStatusPageGroups could be simplified")
		}
	})

	t.Run("a second run creates nothing", func(t *testing.T) {
		before := len(c.tracked)
		if err := c.Process([]core.Service{svc}); err != nil {
			t.Fatal(err)
		}
		if len(c.tracked) != before || c.tracked[key] != id {
			t.Errorf("tracked changed on a second run: %v", c.tracked)
		}
	})

	t.Run("a restarted client reuses the monitor", func(t *testing.T) {
		fresh := connect(t, cfg)
		if err := fresh.SyncState(); err != nil {
			t.Fatal(err)
		}
		if fresh.tracked[key] != id {
			t.Fatalf("restart did not find monitor %d: %v", id, fresh.tracked)
		}
		if err := fresh.Process([]core.Service{svc}); err != nil {
			t.Fatal(err)
		}
		mons, _ := fresh.client.GetMonitors(ctx)
		n := 0
		for _, m := range mons {
			var h monitor.HTTP
			if m.As(&h) == nil && h.URL == "https://"+host {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d monitors for %s after a restart, want 1", n, host)
		}
	})

	t.Run("status page domain binding", func(t *testing.T) {
		bound := svc
		bound.Labels = map[string]string{"mesh.kuma.status_page_binding": "tmc-ci", "mesh.kuma.enable": "false"}
		bound.Routers = []core.Router{{Name: "web", Hosts: []string{"status-" + host}}}
		if err := c.Process([]core.Service{bound}); err != nil {
			t.Fatal(err)
		}
		page, err := c.client.GetStatusPage(ctx, "tmc-ci")
		if err != nil {
			t.Fatal(err)
		}
		groups, _ := c.client.GetStatusPageGroups(ctx, "tmc-ci")
		if !slices.ContainsFunc(groups, func(g statuspage.PublicGroup) bool { return g.Name == "Contract" }) {
			t.Errorf("mapping a domain wiped the page's groups: %+v", groups)
		}
		if !slices.Contains(page.DomainNameList, "status-"+host) {
			t.Errorf("domains = %v, want status-%s", page.DomainNameList, host)
		}
	})
}
