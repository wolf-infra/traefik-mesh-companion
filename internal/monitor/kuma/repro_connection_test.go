package kuma

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kumaClient "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// Reproductions of audit findings on the Kuma connection handling. Each asserts the correct
// behaviour, so it fails while the bug is present.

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

// Claim 1: after the connection drops (post initial sync), TMC never resets the client, so it
// never dials again and every later cycle fails until restart.
func TestReproReconnectsAfterConnectionLost(t *testing.T) {
	old, fresh := newFakeKuma(), newFakeKuma()
	c := connectedClient(t, old, baseConfig(), false)
	var dials atomic.Int32
	c.dial = func(context.Context, string, string, string) (kumaAPI, error) {
		dials.Add(1)
		return fresh, nil
	}

	if err := c.Process([]core.Service{enabled("a", "Host(`a.example.com`)")}); err != nil {
		t.Fatalf("first cycle: %v", err)
	}

	deadConnection(old)
	services := []core.Service{enabled("a", "Host(`a.example.com`)"), enabled("b", "Host(`b.example.com`)")}
	var lastErr error
	for range 5 {
		lastErr = c.Process(services)
		time.Sleep(20 * time.Millisecond) // let a background dial finish
	}

	if dials.Load() == 0 {
		t.Errorf("never dialed again after ErrConnectionLost; last cycle error: %v", lastErr)
	}
	if got := fresh.monitorNames(); len(got) == 0 {
		t.Errorf("no monitor created on the new connection after 5 cycles, still on the dead one (client is old: %v)", c.client == old)
	}
}

// Claim 2: a reconnect builds a new Coordinator; in server mode its listener cannot bind the
// port the first one still holds, so attach requests arriving over HTTP keep landing in the
// old queue, processed against the old (dead) connection.
func TestReproServerCoordinatorFollowsReconnect(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()

	cfg := baseConfig()
	cfg.CoordinatorPort = port
	first, second := newFakeKuma(), newFakeKuma()
	conns := []kumaAPI{first, second}
	var n atomic.Int32
	c := &Client{cfg: cfg, exec: core.NewExecutor(false), tracked: map[string]int64{}}
	c.dial = func(context.Context, string, string, string) (kumaAPI, error) {
		return conns[n.Add(1)-1], nil
	}
	connected := func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.client != nil }

	_ = c.ensureConnected()
	waitFor(t, connected)
	url := "http://127.0.0.1:" + port + "/api/kuma/attach"
	waitFor(t, func() bool {
		resp, err := http.Post(url, "application/json", strings.NewReader("{}"))
		if err == nil {
			_ = resp.Body.Close()
		}
		return err == nil
	})

	c.resetClient() // what doSync does when the connection fails
	_ = c.ensureConnected()
	waitFor(t, connected)
	if c.client != second {
		t.Fatal("setup: reconnect did not use the second connection")
	}
	time.Sleep(100 * time.Millisecond) // let the second coordinator try to bind

	body := `{"monitor_id":7,"monitor_name":"m","labels":{"mesh.kuma.pages":"home:Apps"}}`
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && second.layout("home") == nil && first.layout("home") == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if want := []string{"Apps: 7"}; !reflect.DeepEqual(second.layout("home"), want) {
		t.Errorf("attach over HTTP after reconnect: new connection layout = %v, old connection layout = %v; want it on the new one", second.layout("home"), first.layout("home"))
	}
}

// timeoutOnCreate is a fake whose CreateMonitor behaves like the library when the server
// applied the create but the update event never arrived: a valid ID plus ErrUpdateEventTimeout.
type timeoutOnCreate struct{ *fakeKuma }

func (f timeoutOnCreate) CreateMonitor(ctx context.Context, mon monitor.Monitor) (int64, error) {
	id, err := f.fakeKuma.CreateMonitor(ctx, mon)
	if err != nil {
		return 0, err
	}
	return id, fmt.Errorf("create monitor: %w", &kumaClient.UpdateEventTimeoutError{Command: "add", ID: id, Err: context.DeadlineExceeded})
}

// Claim 3: TMC drops the ID returned with ErrUpdateEventTimeout, so the next cycle creates the
// monitor again.
func TestReproCreateMonitorUpdateEventTimeoutNoDuplicate(t *testing.T) {
	f := newFakeKuma()
	c := connectedClient(t, f, baseConfig(), false)
	api := timeoutOnCreate{f}
	c.client = api
	c.synced = true

	services := []core.Service{enabled("a", "Host(`a.example.com`)")}
	_ = c.Process(services)
	_ = c.Process(services)

	if got := f.monitorNames(); len(got) != 1 {
		t.Errorf("monitors after two cycles = %v, want exactly one (ID from ErrUpdateEventTimeout must be adopted)", got)
	}
}

// Claim 4: the attach queue holds 100 and every cycle re-enqueues every monitor in the same
// order, so with more than 100 monitors the same tail is dropped every cycle, even when the
// queue is fully drained between cycles.
func TestReproMoreThan100MonitorsAllAttached(t *testing.T) {
	f := newFakeKuma()
	c := connectedClient(t, f, baseConfig(), false)
	c.synced = true

	const total = 150
	var services []core.Service
	for i := range total {
		name := fmt.Sprintf("s%03d", i)
		services = append(services, enabled(name, "Host(`"+name+".example.com`)", "mesh.kuma.pages", "home:Apps"))
	}
	for range 3 {
		if err := c.Process(services); err != nil {
			t.Fatal(err)
		}
		drain(c) // best case: the queue is empty before the next cycle
	}

	layout := f.layout("home")
	if len(layout) != 1 {
		t.Fatalf("layout = %v", layout)
	}
	if got := len(strings.Fields(strings.TrimPrefix(layout[0], "Apps:"))); got != total {
		t.Errorf("monitors attached after 3 cycles = %d, want %d", got, total)
	}
}
