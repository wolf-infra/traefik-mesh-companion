package core

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// fakeClock is a settable clock for DeleteGuard.Now.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

// cleanup builds a Cleanup with owned items where keys are stale; deleting one appends its key
// to deleted.
func cleanup(owned int, deleted *[]string, keys ...string) Cleanup {
	c := Cleanup{Owned: owned}
	for _, k := range keys {
		c.Delete(k, func() error { *deleted = append(*deleted, k); return nil })
	}
	return c
}

// keys returns "0".."n-1".
func keys(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprint(i))
	}
	return out
}

func TestDeleteGuardGracePeriod(t *testing.T) {
	var deleted []string
	g := &DeleteGuard{}
	if err := g.Apply(cleanup(10, &deleted, "a")); err != nil || deleted != nil {
		t.Fatalf("first sync: deleted %v, err %v; want nothing yet", deleted, err)
	}
	if !g.Pending() {
		t.Error("Pending() = false with a deletion waiting")
	}
	_ = g.Apply(cleanup(10, &deleted, "a"))
	if !reflect.DeepEqual(deleted, []string{"a"}) {
		t.Errorf("second sync deleted %v, want [a]", deleted)
	}
	if g.Pending() {
		t.Error("Pending() = true after the deletion went through")
	}
}

func TestDeleteGuardItemBackStartsOver(t *testing.T) {
	var deleted []string
	g := &DeleteGuard{}
	_ = g.Apply(cleanup(10, &deleted, "a"))
	_ = g.Apply(cleanup(10, &deleted)) // a is back
	_ = g.Apply(cleanup(10, &deleted, "a"))
	if deleted != nil {
		t.Errorf("deleted %v, want nothing: a was not missing two syncs in a row", deleted)
	}
}

func TestDeleteGuardBrake(t *testing.T) {
	tests := []struct {
		name         string
		owned, stale int
		held         bool
	}{
		{"half of the owned items is held", 6, 3, true},
		{"less than half goes through", 7, 3, false},
		{"under 3 items goes through", 4, 2, false},
		{"emptying the set is held", 1, 1, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var deleted []string
			g := &DeleteGuard{}
			for range 2 {
				_ = g.Apply(cleanup(tc.owned, &deleted, keys(tc.stale)...))
			}
			if held := deleted == nil; held != tc.held {
				t.Errorf("deleted %v, want held=%v", deleted, tc.held)
			}
		})
	}
}

func TestDeleteGuardBrakeReleasesAfterHold(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1_000_000, 0)}
	var deleted []string
	g := &DeleteGuard{Name: "test", Now: clock.now}
	stale := keys(20)
	apply := func() { _ = g.Apply(cleanup(25, &deleted, stale...)) }

	apply() // grace
	apply() // due: the brake engages
	if !g.Pending() {
		t.Fatal("Pending() = false while the brake holds")
	}

	// Halfway through, one more item vanishes: the held set changed, so the hold restarts.
	clock.t = clock.t.Add(brakeHold / 2)
	stale = keys(21)
	apply() // grace for the new one
	apply() // all due; "20" held from now
	clock.t = clock.t.Add(brakeHold/2 + time.Second)
	apply()
	if deleted != nil {
		t.Fatalf("deleted %d items before the grown set was held %s", len(deleted), brakeHold)
	}

	clock.t = clock.t.Add(brakeHold / 2)
	apply()
	slices.Sort(deleted)
	want := keys(21)
	slices.Sort(want)
	if !reflect.DeepEqual(deleted, want) {
		t.Errorf("after the hold deleted %v, want all 21", deleted)
	}
	if g.Pending() {
		t.Error("Pending() = true after the release")
	}
}

func TestDeleteGuardForceSkipsTheBrakeNotTheGrace(t *testing.T) {
	var deleted []string
	g := &DeleteGuard{Force: true}
	_ = g.Apply(cleanup(3, &deleted, keys(3)...))
	if deleted != nil {
		t.Fatalf("Force deleted %v on the first sync; the grace period still applies", deleted)
	}
	_ = g.Apply(cleanup(3, &deleted, keys(3)...))
	if len(deleted) != 3 {
		t.Errorf("Force deleted %v, want all 3 without a hold", deleted)
	}
}

func TestDeleteGuardFailedDeleteIsRetried(t *testing.T) {
	g := &DeleteGuard{}
	calls := 0
	c := Cleanup{Owned: 10}
	c.Delete("a", func() error { calls++; return errors.New("boom") })
	_ = g.Apply(c)
	if err := g.Apply(c); err == nil {
		t.Fatal("Apply() = nil, want the delete error")
	}
	if err := g.Apply(c); err == nil || calls != 2 {
		t.Errorf("calls = %d, err = %v; want the failed delete retried", calls, err)
	}
}
