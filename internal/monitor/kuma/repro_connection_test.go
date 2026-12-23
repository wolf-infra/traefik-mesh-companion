package kuma

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// Reproductions of audit findings on the Kuma connection handling. Each asserts the correct
// behaviour, so it fails while the bug is present.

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
