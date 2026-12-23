package kuma

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// previousAutoColor is the original implementation, kept to prove colors did not change.
func previousAutoColor(tag string) string {
	hash := 5381
	for _, char := range tag {
		hash = ((hash << 5) + hash) + int(char)
	}
	if hash < 0 {
		hash = -hash
	}
	return autoColors[hash%len(autoColors)]
}

func TestGetAutoColor(t *testing.T) {
	tags := []string{
		"", "a", "api", "roma", "prod", "firenze", "backend-api", "prod:red", "staging-eu-west-1",
		"a-much-longer-tag-that-overflows-the-hash", "日本語", strings.Repeat("x", 500),
	}
	for i := range 200 {
		tags = append(tags, fmt.Sprintf("generated-tag-number-%d", i))
	}
	sawOverflow := false
	for _, tag := range tags {
		got := getAutoColor(tag)
		if got != getAutoColor(tag) {
			t.Errorf("%q: color is not deterministic", tag)
		}
		if want := previousAutoColor(tag); got != want {
			t.Errorf("%q: color changed from %s to %s", tag, want, got)
		}
		hash := 5381
		for _, c := range tag {
			hash = hash*33 + int(c)
		}
		sawOverflow = sawOverflow || hash < 0
	}
	if !sawOverflow {
		t.Error("no tag overflowed the hash: the negative branch is untested")
	}
}

func TestBuildTagDefs(t *testing.T) {
	tests := []struct {
		name     string
		defaults []string
		labels   map[string]string
		want     []TagDef
	}{
		{"nothing", nil, nil, nil},
		{"defaults only", []string{"roma"}, nil, []TagDef{{"roma", getAutoColor("roma")}}},
		{
			name:     "defaults, labels, explicit colors and duplicates",
			defaults: []string{"global-tag"},
			labels:   map[string]string{"mesh.kuma.tags": "api, custom-tag:#ff0000, api"},
			want:     []TagDef{{"global-tag", getAutoColor("global-tag")}, {"api", getAutoColor("api")}, {"custom-tag", "#ff0000"}},
		},
		{
			name:     "a label cannot recolor a default tag",
			defaults: []string{"prod:#00ff00"},
			labels:   map[string]string{"mesh.kuma.tags": "prod:#ff0000"},
			want:     []TagDef{{"prod", "#00ff00"}},
		},
		{
			name:   "empty entries and an empty color are ignored",
			labels: map[string]string{"mesh.kuma.tags": " , web: , ,"},
			want:   []TagDef{{"web", getAutoColor("web")}},
		},
		{
			name:   "only the first colon splits name and color",
			labels: map[string]string{"mesh.kuma.tags": "env:rgb(1:2:3)"},
			want:   []TagDef{{"env", "rgb(1:2:3)"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &TagManager{cfg: &Config{DefaultTags: tc.defaults}}
			if got := m.buildTagDefs(tc.labels); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("buildTagDefs() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestTagManagerSyncState(t *testing.T) {
	f := newFakeKuma()
	f.tags["roma"] = tagOf(7, "roma")
	m := NewTagManager(f, &Config{})
	if err := m.SyncState(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.tagsCache["roma"] != 7 {
		t.Errorf("cache = %v", m.tagsCache)
	}

	f.fail["GetTags"] = errInjected
	if err := NewTagManager(f, &Config{}).SyncState(context.Background()); err == nil {
		t.Error("SyncState() = nil, want error")
	}
}

func TestSeedMonitorTags(t *testing.T) {
	m := NewTagManager(nil, &Config{})
	m.SeedMonitorTags(1, []int64{7, 8})
	m.SeedMonitorTags(1, []int64{9})
	m.SeedMonitorTags(2, nil)
	want := map[int64]map[int64]bool{1: {7: true, 8: true, 9: true}, 2: {}}
	if !reflect.DeepEqual(m.attachedCache, want) {
		t.Errorf("attachedCache = %v, want %v", m.attachedCache, want)
	}
}

func TestEnsureTag(t *testing.T) {
	t.Run("cached tags make no call", func(t *testing.T) {
		f := newFakeKuma()
		m := NewTagManager(f, &Config{})
		m.tagsCache["roma"] = 7
		if id, err := m.ensureTag(context.Background(), "roma", "#000"); id != 7 || err != nil || len(f.takeCalls()) != 0 {
			t.Errorf("ensureTag() = %d, %v", id, err)
		}
	})
	t.Run("missing tags are created and cached", func(t *testing.T) {
		f := newFakeKuma()
		m := NewTagManager(f, &Config{})
		id, err := m.ensureTag(context.Background(), "new", "#123456")
		if err != nil || id == 0 || m.tagsCache["new"] != id || f.tags["new"].Color != "#123456" {
			t.Errorf("ensureTag() = %d, %v; cache %v", id, err, m.tagsCache)
		}
	})
	t.Run("creation fails", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["CreateTag"] = errInjected
		m := NewTagManager(f, &Config{})
		if id, err := m.ensureTag(context.Background(), "new", "#000"); err == nil || id != 0 {
			t.Errorf("ensureTag() = %d, %v; want error", id, err)
		}
		if _, cached := m.tagsCache["new"]; cached {
			t.Error("a failed tag must not be cached")
		}
	})
}

func TestProcessTags(t *testing.T) {
	cfg := &Config{DefaultTags: []string{"roma"}}
	labels := map[string]string{"mesh.kuma.tags": "prod"}

	t.Run("creates and attaches tags once", func(t *testing.T) {
		f := newFakeKuma()
		m := NewTagManager(f, cfg)
		for range 2 {
			if err := m.ProcessTags(context.Background(), 1, labels); err != nil {
				t.Fatal(err)
			}
		}
		if got := len(f.monitorTags[1]); got != 2 {
			t.Errorf("monitor has %d tags, want 2", got)
		}
		if got := f.countCalls("AddMonitorTag"); got != 2 {
			t.Errorf("AddMonitorTag calls = %d, want 2 (second run is cached)", got)
		}
	})

	t.Run("tags already attached on the server are not re-sent", func(t *testing.T) {
		f := newFakeKuma()
		f.tags["roma"] = tagOf(7, "roma")
		m := NewTagManager(f, cfg)
		_ = m.SyncState(context.Background())
		m.SeedMonitorTags(1, []int64{7})
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if f.countCalls("AddMonitorTag") != 0 {
			t.Error("a seeded attachment must not be sent again")
		}
	})

	t.Run("a duplicate reported by the server is cached", func(t *testing.T) {
		f := newFakeKuma()
		f.tags["roma"] = tagOf(7, "roma")
		f.monitorTags[1] = []int64{7} // attached on the server, unknown locally
		m := NewTagManager(f, cfg)
		_ = m.SyncState(context.Background())
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if got := f.countCalls("AddMonitorTag"); got != 1 {
			t.Errorf("AddMonitorTag calls = %d, want 1", got)
		}
	})

	t.Run(`an "already" error is also treated as attached`, func(t *testing.T) {
		f := newFakeKuma()
		m := NewTagManager(f, cfg)
		_, _ = m.ensureTag(context.Background(), "roma", "#000")
		f.failAttach[m.tagsCache["roma"]] = errors.New("Tag already added")
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if got := f.countCalls("AddMonitorTag"); got != 1 {
			t.Errorf("AddMonitorTag calls = %d, want 1", got)
		}
	})

	t.Run("other attach errors are retried next time", func(t *testing.T) {
		f := newFakeKuma()
		m := NewTagManager(f, cfg)
		_, _ = m.ensureTag(context.Background(), "roma", "#000")
		f.failAttach[m.tagsCache["roma"]] = errInjected
		if err := m.ProcessTags(context.Background(), 1, nil); !errors.Is(err, errInjected) {
			t.Errorf("ProcessTags() = %v, want %v", err, errInjected)
		}
		delete(f.failAttach, m.tagsCache["roma"])
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if got := len(f.monitorTags[1]); got != 1 {
			t.Errorf("monitor has %d tags, want 1 after the retry", got)
		}
	})

	t.Run("a tag that cannot be created is skipped and reported", func(t *testing.T) {
		f := newFakeKuma()
		f.fail["CreateTag"] = errInjected
		m := NewTagManager(f, cfg)
		if err := m.ProcessTags(context.Background(), 1, labels); !errors.Is(err, errInjected) {
			t.Errorf("ProcessTags() = %v, want %v", err, errInjected)
		}
		if f.countCalls("AddMonitorTag") != 0 {
			t.Error("nothing should be attached")
		}
	})

	t.Run("no tags at all makes no call", func(t *testing.T) {
		f := newFakeKuma()
		m := NewTagManager(f, &Config{})
		if err := m.ProcessTags(context.Background(), 1, nil); err != nil {
			t.Fatal(err)
		}
		if len(f.takeCalls()) != 0 {
			t.Error("unexpected calls")
		}
	})
}
