package cloudflare

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/config"
	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const (
	testToken = "cf-token"
	testOwner = "tmc"
)

type fakeZone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type fakeRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied *bool  `json:"proxied,omitempty"`
	TTL     int    `json:"ttl"`
	Comment string `json:"comment,omitempty"`
}

// fakeCloudflare is an in-memory Cloudflare v4 API (zones and DNS records only).
type fakeCloudflare struct {
	mu      sync.Mutex
	zones   []fakeZone
	records map[string][]fakeRecord // zone ID -> records
	fail    map[string]int          // "METHOD /path" -> status to return instead
	badJSON map[string]bool
	writes  []string
	reads   []string
	nextID  int
}

func newFakeCloudflare(t *testing.T, zones ...fakeZone) (*fakeCloudflare, *httptest.Server) {
	t.Helper()
	f := &fakeCloudflare{zones: zones, records: map[string][]fakeRecord{}, fail: map[string]int{}, badJSON: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeCloudflare) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	key := r.Method + " " + r.URL.Path
	if r.Method == http.MethodGet {
		f.reads = append(f.reads, key)
	} else {
		f.writes = append(f.writes, key)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		writeEnvelope(w, http.StatusForbidden, nil, nil)
		return
	}
	if status, ok := f.fail[key]; ok {
		writeEnvelope(w, status, nil, nil)
		return
	}
	if f.badJSON[key] {
		_, _ = w.Write([]byte(`{not json`))
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case len(parts) == 1 && parts[0] == "zones" && r.Method == http.MethodGet:
		writePage(w, r, f.zones, 20, 5, 50)
	case len(parts) == 3 && parts[0] == "zones" && parts[2] == "dns_records":
		zoneID := parts[1]
		switch r.Method {
		case http.MethodGet:
			writePage(w, r, f.records[zoneID], 100, 1, 5000000)
		case http.MethodPost:
			var rec fakeRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			f.nextID++
			rec.ID = fmt.Sprintf("new-%d", f.nextID)
			f.records[zoneID] = append(f.records[zoneID], rec)
			writeEnvelope(w, http.StatusOK, rec, nil)
		}
	case len(parts) == 4 && parts[0] == "zones" && parts[2] == "dns_records":
		f.mutateRecord(w, r, parts[1], parts[3])
	default:
		writeEnvelope(w, http.StatusNotFound, nil, nil)
	}
}

func (f *fakeCloudflare) mutateRecord(w http.ResponseWriter, r *http.Request, zoneID, recordID string) {
	recs := f.records[zoneID]
	for i, rec := range recs {
		if rec.ID != recordID {
			continue
		}
		switch r.Method {
		case http.MethodPatch:
			upd := rec // a PATCH keeps the fields it does not send
			_ = json.NewDecoder(r.Body).Decode(&upd)
			upd.ID = recordID
			recs[i] = upd
			writeEnvelope(w, http.StatusOK, upd, nil)
		case http.MethodDelete:
			f.records[zoneID] = append(recs[:i], recs[i+1:]...)
			// The spec's 200 response for a delete is only {"result":{"id":...}}: no success.
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]string{"id": recordID}})
		}
		return
	}
	writeEnvelope(w, http.StatusNotFound, nil, nil)
}

func writeEnvelope(w http.ResponseWriter, status int, result any, info map[string]int) {
	body := map[string]any{"success": status < 300, "errors": []any{}, "messages": []any{}, "result": result}
	if status >= 300 {
		body["errors"] = []any{map[string]any{"code": status, "message": "injected failure"}}
	}
	if info != nil {
		body["result_info"] = info
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writePage serves one page of items, honouring page and per_page like the real API: each
// endpoint has its own default and bounds (spec: zones 20, 5-50; DNS records 100, 1-5000000),
// and an out-of-range per_page is a 400.
func writePage[T any](w http.ResponseWriter, r *http.Request, items []T, defaultPerPage, minPerPage, maxPerPage int) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage := defaultPerPage
	if v := r.URL.Query().Get("per_page"); v != "" {
		perPage, _ = strconv.Atoi(v)
		if perPage < minPerPage || perPage > maxPerPage {
			writeEnvelope(w, http.StatusBadRequest, nil, nil)
			return
		}
	}
	if page < 1 {
		page = 1
	}
	start := min((page-1)*perPage, len(items))
	end := min(start+perPage, len(items))
	pageItems := append([]T{}, items[start:end]...)
	totalPages := (len(items) + perPage - 1) / perPage
	writeEnvelope(w, http.StatusOK, pageItems, map[string]int{
		"page": page, "per_page": perPage, "count": len(pageItems), "total_count": len(items), "total_pages": totalPages,
	})
}

// state returns "zone/name=content(type)" for every record, sorted, with "+proxy" when proxied
// and the comment, if any, in brackets.
func (f *fakeCloudflare) state() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for zone, recs := range f.records {
		for _, r := range recs {
			s := fmt.Sprintf("%s/%s=%s(%s)", zone, r.Name, r.Content, r.Type)
			if r.Proxied != nil && *r.Proxied {
				s += "+proxy"
			}
			if r.Comment != "" {
				s += "[" + r.Comment + "]"
			}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func (f *fakeCloudflare) writeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.writes...)
	sort.Strings(out)
	return out
}

func (f *fakeCloudflare) readCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.reads...)
	sort.Strings(out)
	return out
}

func (f *fakeCloudflare) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes, f.reads = nil, nil
}

func newTestClient(t *testing.T, srv *httptest.Server, target string, p config.Pipeline, dryRun bool) *Client {
	t.Helper()
	c := &Client{
		cfCfg:       &Config{Token: testToken, Target: target},
		owner:       testOwner,
		pipelineCfg: &p,
		exec:        core.NewExecutor(dryRun),
		zoneMap:     map[string]string{},
		http:        srv.Client(),
		baseURL:     srv.URL,
		now:         time.Now,
	}
	if err := c.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return c
}
