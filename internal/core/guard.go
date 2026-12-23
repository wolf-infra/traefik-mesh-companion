package core

import (
	"errors"
	"log/slog"
	"time"
)

const (
	// graceSyncs is how many consecutive syncs an owned item must be missing before it is deleted.
	graceSyncs = 2
	// brakeHold is how long a mass deletion waits before it goes ahead.
	brakeHold = 10 * time.Minute
)

// Cleanup is what one sync would delete: the items this instance owns, and the owned items that
// are no longer wanted, keyed by a stable ID, each with the function that deletes it.
type Cleanup struct {
	Owned   int
	Deletes map[string]func() error
}

// Delete adds a deletion candidate.
func (c *Cleanup) Delete(key string, fn func() error) {
	if c.Deletes == nil {
		c.Deletes = make(map[string]func() error)
	}
	c.Deletes[key] = fn
}

// DeleteGuard stands between a provider's cleanup and the API, so a bad discovery (empty list,
// filter typo, a CRD briefly gone) cannot wipe everything at once:
//   - grace period: an item is deleted only once it has been missing for graceSyncs syncs in a row;
//   - brake: when a sync would delete at least half of the owned items (and at least 3), or all of
//     them, every deletion is held until the same ones have been held for brakeHold.
//
// Force skips the brake, not the grace period. State lives in memory: a restart resets it, which
// only delays deletions. The zero value is ready to use.
type DeleteGuard struct {
	Name  string           // provider name for logs
	Force bool             // CLEANUP_FORCE
	Now   func() time.Time // tests swap the clock; nil means time.Now

	missing map[string]*pending
}

type pending struct {
	syncs int       // consecutive syncs the item was a candidate
	held  time.Time // when the brake first held it; zero if never
}

// Pending reports whether deletions are waiting, so the provider keeps syncing even when
// nothing it discovers changes.
func (g *DeleteGuard) Pending() bool { return len(g.missing) > 0 }

// Apply runs the deletions in c that are due and returns their errors.
func (g *DeleteGuard) Apply(c Cleanup) error {
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}

	// Items no longer candidates (back, or deleted) start over.
	for key := range g.missing {
		if _, ok := c.Deletes[key]; !ok {
			delete(g.missing, key)
		}
	}
	if g.missing == nil {
		g.missing = make(map[string]*pending)
	}
	var due []string
	for key := range c.Deletes {
		p := g.missing[key]
		if p == nil {
			p = &pending{}
			g.missing[key] = p
		}
		if p.syncs++; p.syncs >= graceSyncs {
			due = append(due, key)
		}
	}
	if deferred := len(c.Deletes) - len(due); deferred > 0 {
		slog.Debug("Deferring deletions until the items stay missing", "provider", g.Name, "count", deferred)
	}
	if len(due) == 0 {
		return nil
	}

	mass := (len(due) >= 3 && 2*len(due) >= c.Owned) || len(due) >= c.Owned
	if mass && !g.Force {
		var newest time.Time
		for _, key := range due {
			p := g.missing[key]
			if p.held.IsZero() {
				p.held = now()
			}
			if p.held.After(newest) {
				newest = p.held
			}
		}
		if wait := brakeHold - now().Sub(newest); wait > 0 {
			slog.Warn("Holding a mass deletion; set CLEANUP_FORCE=true to delete now",
				"provider", g.Name, "count", len(due), "owned", c.Owned, "release_in", wait.Round(time.Second))
			return nil
		}
		slog.Warn("Mass deletion held long enough, deleting", "provider", g.Name, "count", len(due), "owned", c.Owned)
	}

	var errs []error
	for _, key := range due {
		if err := c.Deletes[key](); err != nil {
			errs = append(errs, err) // still due: retried on the next sync
			continue
		}
		delete(g.missing, key)
	}
	return errors.Join(errs...)
}
