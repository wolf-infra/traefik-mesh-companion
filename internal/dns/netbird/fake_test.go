package netbird

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const testToken = "secret"

// fakeNetBird is an in-memory NetBird DNS API.
type fakeNetBird struct {
	mu      sync.Mutex
	zones   []Zone
	records map[string][]Record // zone ID -> records
	fail    map[string]int      // "METHOD /path" -> status to return instead
	badJSON map[string]bool     // "METHOD /path" -> return a malformed body
	writes  []string            // mutating calls, "METHOD /path"
	reads   []string            // GET calls
	nextID  int
}

func newFakeNetBird(t *testing.T, zones ...Zone) (*fakeNetBird, *httptest.Server) {
	t.Helper()
	f := &fakeNetBird{zones: zones, records: map[string][]Record{}, fail: map[string]int{}, badJSON: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeNetBird) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	key := r.Method + " " + r.URL.Path
	if r.Method == http.MethodGet {
		f.reads = append(f.reads, key)
	} else {
		f.writes = append(f.writes, key)
	}
	if r.Header.Get("Authorization") != "Token "+testToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if status, ok := f.fail[key]; ok {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"injected failure"}`))
		return
	}
	if f.badJSON[key] {
		_, _ = w.Write([]byte(`{not json`))
		return
	}

	var zoneID, recordID string
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/dns/zones":
		_ = json.NewEncoder(w).Encode(f.zones)
	case scan(r.URL.Path, "/dns/zones/%s/records/%s", &zoneID, &recordID):
		f.mutateRecord(w, r, zoneID, recordID)
	case scan(r.URL.Path, "/dns/zones/%s/records", &zoneID):
		switch r.Method {
		case http.MethodGet:
			recs := f.records[zoneID]
			if recs == nil {
				recs = []Record{}
			}
			_ = json.NewEncoder(w).Encode(recs)
		case http.MethodPost:
			var rec Record
			_ = json.NewDecoder(r.Body).Decode(&rec)
			f.nextID++
			rec.ID = fmt.Sprintf("new-%d", f.nextID)
			f.records[zoneID] = append(f.records[zoneID], rec)
			_ = json.NewEncoder(w).Encode(rec)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeNetBird) mutateRecord(w http.ResponseWriter, r *http.Request, zoneID, recordID string) {
	recs := f.records[zoneID]
	for i, rec := range recs {
		if rec.ID != recordID {
			continue
		}
		switch r.Method {
		case http.MethodPut:
			var upd Record
			_ = json.NewDecoder(r.Body).Decode(&upd)
			upd.ID = recordID
			recs[i] = upd
		case http.MethodDelete:
			f.records[zoneID] = append(recs[:i], recs[i+1:]...)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

// scan matches path against a pattern of literal segments and %s placeholders.
func scan(path, pattern string, dst ...*string) bool {
	var p, q []string
	p = splitPath(pattern)
	q = splitPath(path)
	if len(p) != len(q) {
		return false
	}
	n := 0
	for i := range p {
		if p[i] == "%s" {
			*dst[n] = q[i]
			n++
		} else if p[i] != q[i] {
			return false
		}
	}
	return true
}

func splitPath(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '/' {
			if i > start {
				out = append(out, s[start:i])
			}
			start = i + 1
		}
	}
	return out
}

// state returns "zone/name=content(type)" for every record, sorted.
func (f *fakeNetBird) state() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for zone, recs := range f.records {
		for _, r := range recs {
			out = append(out, fmt.Sprintf("%s/%s=%s(%s)", zone, r.Name, r.Content, r.Type))
		}
	}
	sort.Strings(out)
	return out
}

func (f *fakeNetBird) writeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.writes...)
	sort.Strings(out)
	return out
}

func (f *fakeNetBird) readCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.reads...)
	sort.Strings(out)
	return out
}

func (f *fakeNetBird) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes, f.reads = nil, nil
}

// newTestClient returns an initialized client talking to srv.
func newTestClient(t *testing.T, srv *httptest.Server, p config.Pipeline, dryRun bool) *Client {
	t.Helper()
	c := &Client{
		nbCfg:       &Config{Token: testToken, APIURL: srv.URL, Target: "10.0.0.1"},
		pipelineCfg: &p,
		exec:        core.NewExecutor(dryRun),
		httpClient:  srv.Client(),
		zoneMap:     map[string]string{},
		owned:       map[string]bool{},
		now:         time.Now,
	}
	if err := c.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return c
}
