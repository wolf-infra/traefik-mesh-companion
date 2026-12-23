package gatus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

const (
	testKey   = "bridge-key"
	testOwner = "tmc"
)

// fakeBridge mimics gatus-api-bridge: POST never overwrites (an existing name/group returns 200
// unchanged), DELETE of an unknown endpoint returns 404, and Body/Client/UI are not stored.
type fakeBridge struct {
	mu        sync.Mutex
	endpoints map[endpointKey]GatusEndpoint
	fail      map[string]int // "METHOD" -> status to return instead
	badJSON   bool
	calls     []string
	authSeen  []string
}

func newFakeBridge(t *testing.T, existing ...GatusEndpoint) (*fakeBridge, *httptest.Server) {
	t.Helper()
	f := &fakeBridge{endpoints: map[endpointKey]GatusEndpoint{}, fail: map[string]int{}}
	for _, ep := range existing {
		f.endpoints[keyOf(ep)] = ep
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeBridge) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.authSeen = append(f.authSeen, r.Header.Get("Authorization"))
	if r.URL.Path != "/api/v1/endpoints" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if status, ok := f.fail[r.Method]; ok {
		f.calls = append(f.calls, r.Method+" (failed)")
		http.Error(w, "injected failure", status)
		return
	}

	switch r.Method {
	case http.MethodGet:
		f.calls = append(f.calls, "GET")
		if f.badJSON {
			_, _ = w.Write([]byte(`{not json`))
			return
		}
		list := []GatusEndpoint{}
		for _, ep := range f.endpoints {
			list = append(list, ep)
		}
		_ = json.NewEncoder(w).Encode(list)
	case http.MethodPost:
		var ep GatusEndpoint
		_ = json.NewDecoder(r.Body).Decode(&ep)
		f.calls = append(f.calls, "POST "+ep.Group+"/"+ep.Name)
		if _, exists := f.endpoints[keyOf(ep)]; exists {
			_, _ = w.Write([]byte(`{"status":"exists"}`))
			return
		}
		ep.Body, ep.Client, ep.UI = "", nil, nil // not persisted by the bridge
		f.endpoints[keyOf(ep)] = ep
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"created"}`))
	case http.MethodDelete:
		key := endpointKey{r.URL.Query().Get("group"), r.URL.Query().Get("name")}
		f.calls = append(f.calls, "DELETE "+key.group+"/"+key.name)
		if _, exists := f.endpoints[key]; !exists {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		delete(f.endpoints, key)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// state returns "group/name -> url" for every stored endpoint, sorted.
func (f *fakeBridge) state() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k, ep := range f.endpoints {
		out = append(out, k.group+"/"+k.name+" -> "+ep.URL)
	}
	sort.Strings(out)
	return out
}

func (f *fakeBridge) takeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func newTestClient(srv *httptest.Server, autoEnable, dryRun bool) *Client {
	return &Client{
		cfg:     &Config{BridgeURL: srv.URL, APIKey: testKey, AutoEnable: autoEnable, Owner: testOwner, Cleanup: true},
		exec:    core.NewExecutor(dryRun),
		http:    srv.Client(),
		tracked: map[endpointKey]GatusEndpoint{},
	}
}

// mine marks ep as owned by clients from newTestClient.
func mine(ep GatusEndpoint) GatusEndpoint {
	return (&Client{cfg: &Config{Owner: testOwner}}).owned(ep)
}
