package kuma

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/breml/go-uptime-kuma-client/tag"
)

// TagDef is our internal representation for UI tags
type TagDef struct {
	Name  string
	Color string
}

type TagManager struct {
	client        kumaAPI
	cfg           *Config
	tagsCache     map[string]int64
	attachedCache map[int64]map[int64]bool // monitorID -> tagID -> exists
	mu            sync.RWMutex             // Protects both caches
}

func NewTagManager(client kumaAPI, cfg *Config) *TagManager {
	return &TagManager{
		client:        client,
		cfg:           cfg,
		tagsCache:     make(map[string]int64),
		attachedCache: make(map[int64]map[int64]bool),
	}
}

// SyncState populates the local cache of tags from Uptime Kuma
func (m *TagManager) SyncState(ctx context.Context) error {
	slog.Info("Syncing tags from Uptime Kuma...")
	tags, err := m.client.GetTags(ctx)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range tags {
		m.tagsCache[t.Name] = t.ID
	}

	slog.Info("Tag cache synchronized", "tags", len(m.tagsCache))
	return nil
}

// SeedMonitorTags pre-populates the cache with tags already attached on the server
// so we don't duplicate them on restart.
func (m *TagManager) SeedMonitorTags(monitorID int64, existingTagIDs []int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.attachedCache[monitorID] == nil {
		m.attachedCache[monitorID] = make(map[int64]bool)
	}

	for _, tagID := range existingTagIDs {
		m.attachedCache[monitorID][tagID] = true
	}
}

// ensureTag checks if a tag exists, and if not, creates it in Uptime Kuma
func (m *TagManager) ensureTag(ctx context.Context, name, color string) (int64, error) {
	m.mu.RLock()
	if id, exists := m.tagsCache[name]; exists {
		m.mu.RUnlock()
		return id, nil
	}
	m.mu.RUnlock()

	slog.Info("Creating missing tag", "tag", name)
	newTag := tag.Tag{
		Name:  name,
		Color: color,
	}

	id, err := m.client.CreateTag(ctx, newTag)
	if err != nil {
		return 0, err
	}

	m.mu.Lock()
	m.tagsCache[name] = id
	m.mu.Unlock()

	return id, nil
}

// ProcessTags builds the tags, ensures they exist, and attaches them to the monitor. A tag that
// fails does not stop the others; their errors are joined.
func (m *TagManager) ProcessTags(ctx context.Context, monitorID int64, labels map[string]string) error {
	desiredTags := m.buildTagDefs(labels)

	// Ensure our map exists for this specific monitor
	m.mu.Lock()
	if m.attachedCache[monitorID] == nil {
		m.attachedCache[monitorID] = make(map[int64]bool)
	}
	m.mu.Unlock()

	var errs []error
	for _, tDef := range desiredTags {
		tagID, err := m.ensureTag(ctx, tDef.Name, tDef.Color)
		if err != nil {
			errs = append(errs, fmt.Errorf("creating tag %q: %w", tDef.Name, err))
			continue
		}
		if tagID == 0 {
			continue
		}

		// --- THE DEDUPLICATION CHECK ---
		m.mu.RLock()
		alreadyAttached := m.attachedCache[monitorID][tagID]
		m.mu.RUnlock()

		if alreadyAttached {
			continue // Skip API call entirely, we already attached it during this session!
		}

		// Attach tag to monitor
		_, err = m.client.AddMonitorTag(ctx, tagID, monitorID, "")

		if err != nil {
			errStr := strings.ToLower(err.Error())
			// If Uptime Kuma actually catches the duplicate, it will throw an error. We cache it anyway.
			if strings.Contains(errStr, "unique constraint") || strings.Contains(errStr, "already") {
				m.mu.Lock()
				m.attachedCache[monitorID][tagID] = true
				m.mu.Unlock()
			} else {
				errs = append(errs, fmt.Errorf("attaching tag %q to monitor %d: %w", tDef.Name, monitorID, err))
			}
		} else {
			// Success! Cache it so we never send this exact request again
			m.mu.Lock()
			m.attachedCache[monitorID][tagID] = true
			m.mu.Unlock()
		}
	}
	return errors.Join(errs...)
}

// buildTagDefs parses default tags, container labels, and color overrides
func (m *TagManager) buildTagDefs(labels map[string]string) []TagDef {
	var tags []TagDef
	tagTracker := make(map[string]bool)

	processTag := func(rawTag string) {
		rawTag = strings.TrimSpace(rawTag)
		if rawTag == "" {
			return
		}

		tagName := rawTag
		tagColor := ""

		parts := strings.SplitN(rawTag, ":", 2)
		if len(parts) == 2 {
			tagName = strings.TrimSpace(parts[0])
			tagColor = strings.TrimSpace(parts[1])
		}

		if !tagTracker[tagName] {
			tagTracker[tagName] = true

			if tagColor == "" {
				tagColor = getAutoColor(tagName)
			}

			tags = append(tags, TagDef{
				Name:  tagName,
				Color: tagColor,
			})
		}
	}

	for _, t := range m.cfg.DefaultTags {
		processTag(t)
	}

	if val := labels["mesh.kuma.tags"]; val != "" {
		for _, t := range strings.Split(val, ",") {
			processTag(t)
		}
	}

	return tags
}

// autoColors is the palette getAutoColor picks from.
var autoColors = []string{
	"#ef4444", "#f97316", "#f59e0b", "#eab308", "#84cc16", "#22c55e",
	"#10b981", "#14b8a6", "#06b6d4", "#0ea5e9", "#3b82f6", "#6366f1",
	"#8b5cf6", "#a855f7", "#d946ef", "#ec4899", "#f43f5e",
	"#dc2626", "#ea580c", "#d97706", "#ca8a04", "#65a30d", "#16a34a",
	"#059669", "#0d9488", "#0891b2", "#0284c7", "#2563eb", "#4f46e5",
	"#7c3aed", "#9333ea", "#c026d3", "#db2777", "#e11d48",
}

// getAutoColor assigns a consistent, repeatable color based on the tag's text (djb2 hash).
func getAutoColor(tag string) string {
	hash := 5381
	for _, char := range tag {
		hash = ((hash << 5) + hash) + int(char)
	}
	// The hash overflows for long tags. Taking the absolute value after the modulo gives the
	// same index as abs-then-mod, without -MinInt overflowing into a negative index.
	idx := hash % len(autoColors)
	if idx < 0 {
		idx = -idx
	}
	return autoColors[idx]
}
