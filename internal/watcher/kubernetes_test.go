package watcher

import (
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI serves fixture lists and watch streams, recording the bearer tokens it saw.
type fakeAPI struct {
	mu       sync.Mutex
	tokens   []string
	status   map[string]int    // path → forced status
	body     map[string]string // path → forced body
	watchOut map[string]string // path → raw watch stream
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.tokens = append(f.tokens, r.Header.Get("Authorization"))
	status, body, stream := f.status[r.URL.Path], f.body[r.URL.Path], f.watchOut[r.URL.Path]
	f.mu.Unlock()

	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
		return
	}
	if r.URL.Query().Get("watch") == "1" {
		if stream == "hang" {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(stream))
		return
	}
	if body != "" {
		_, _ = w.Write([]byte(body))
		return
	}
	fixture := map[string]string{
		"/apis/networking.k8s.io/v1/ingresses":    "testdata/ingresses.json",
		"/apis/traefik.io/v1alpha1/ingressroutes": "testdata/ingressroutes.json",
	}[r.URL.Path]
	http.ServeFile(w, r, fixture)
}

func newTestKube(t *testing.T, api *fakeAPI) (*Kubernetes, string) {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte("token-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k := newKubernetes(srv.URL, tokenPath, srv.Client())
	k.retry = time.Millisecond
	return k, tokenPath
}

func TestKubernetes_ListBothKinds(t *testing.T) {
	api := &fakeAPI{}
	k, tokenPath := newTestKube(t, api)

	services, err := k.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range services {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "default/whoami,media/my.app,adguard/adguard,apps/multi" {
		t.Errorf("services = %s", got)
	}

	// Token is re-read on every request (projected tokens rotate).
	if err := os.WriteFile(tokenPath, []byte("token-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := k.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if api.tokens[0] != "Bearer token-1" || api.tokens[len(api.tokens)-1] != "Bearer token-2" {
		t.Errorf("tokens = %v", api.tokens)
	}
}

func TestKubernetes_MissingCRDIsSkipped(t *testing.T) {
	api := &fakeAPI{status: map[string]int{"/apis/traefik.io/v1alpha1/ingressroutes": http.StatusNotFound}}
	k, _ := newTestKube(t, api)

	for range 2 { // second pass must not flip the state again (log once)
		services, err := k.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(services) != 2 {
			t.Errorf("expected only the 2 Ingress services, got %d", len(services))
		}
	}
	if !k.resources[1].missing.Load() {
		t.Error("IngressRoute should be marked missing")
	}

	// CRD gets installed later.
	api.mu.Lock()
	api.status = nil
	api.mu.Unlock()
	if _, err := k.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if k.resources[1].missing.Load() {
		t.Error("IngressRoute should be available again")
	}
}

func TestKubernetes_VanishingResourceFailsTheList(t *testing.T) {
	// A kind that listed fine and then 404s (CRD briefly unavailable) fails the list for
	// vanishGrace cycles, so processors never see its routes as gone; then it counts as uninstalled.
	for i, path := range []string{"/apis/networking.k8s.io/v1/ingresses", "/apis/traefik.io/v1alpha1/ingressroutes"} {
		t.Run(path, func(t *testing.T) {
			api := &fakeAPI{}
			k, _ := newTestKube(t, api)
			all, err := k.List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			setStatus := func(status map[string]int) {
				api.mu.Lock()
				api.status = status
				api.mu.Unlock()
			}

			setStatus(map[string]int{path: http.StatusNotFound})
			for cycle := 1; cycle <= vanishGrace; cycle++ {
				if services, err := k.List(context.Background()); err == nil {
					t.Fatalf("cycle %d: List() = %d services, nil error; processors would delete its records", cycle, len(services))
				}
			}
			for range 2 { // accepted as uninstalled, and stays skipped
				services, err := k.List(context.Background())
				if err != nil || len(services) != 2 || !k.resources[i].missing.Load() {
					t.Fatalf("after %d cycles: List() = %d services, %v; want the other kind's 2", vanishGrace, len(services), err)
				}
			}

			// It comes back, then vanishes again: the grace starts over.
			setStatus(nil)
			if services, err := k.List(context.Background()); err != nil || len(services) != len(all) {
				t.Fatalf("back: List() = %d services, %v; want %d", len(services), err, len(all))
			}
			setStatus(map[string]int{path: http.StatusNotFound})
			if _, err := k.List(context.Background()); err == nil {
				t.Error("vanishing again: List() = nil error, want the grace to start over")
			}
		})
	}
}

func TestKubernetes_ListErrors(t *testing.T) {
	tests := []struct {
		name string
		api  *fakeAPI
		want string
	}{
		{"server error fails whole list", &fakeAPI{
			status: map[string]int{"/apis/traefik.io/v1alpha1/ingressroutes": http.StatusInternalServerError},
			body:   map[string]string{"/apis/traefik.io/v1alpha1/ingressroutes": "etcd unavailable"},
		}, "list IngressRoute: 500 Internal Server Error: etcd unavailable"},
		{"forbidden", &fakeAPI{
			status: map[string]int{"/apis/networking.k8s.io/v1/ingresses": http.StatusForbidden},
		}, "list Ingress: 403 Forbidden"},
		{"bad json", &fakeAPI{
			body: map[string]string{"/apis/networking.k8s.io/v1/ingresses": "{not json"},
		}, "decode Ingress list"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k, _ := newTestKube(t, tt.api)
			_, err := k.List(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestKubernetes_RequestFailures(t *testing.T) {
	k, tokenPath := newTestKube(t, &fakeAPI{})
	if err := os.Remove(tokenPath); err != nil {
		t.Fatal(err)
	}
	if _, err := k.List(context.Background()); err == nil || !strings.Contains(err.Error(), "token") {
		t.Errorf("missing token: err = %v", err)
	}

	k, _ = newTestKube(t, &fakeAPI{})
	k.baseURL = "http://127.0.0.1:1" // nothing listens here
	if _, err := k.List(context.Background()); err == nil {
		t.Error("expected connection error")
	}

	k.baseURL = "http://bad\x7f"
	if _, err := k.List(context.Background()); err == nil {
		t.Error("expected invalid URL error")
	}
}

func TestKubernetes_WatchTriggers(t *testing.T) {
	api := &fakeAPI{
		watchOut: map[string]string{
			"/apis/networking.k8s.io/v1/ingresses": `{"type":"ADDED","object":{}}` + "\n" + `{"type":"MODIFIED","object":{}}`,
			// ERROR events and garbage make the watcher reconnect.
			"/apis/traefik.io/v1alpha1/ingressroutes": `{"type":"ERROR","object":{"code":410}}`,
		},
	}
	k, _ := newTestKube(t, api)
	trigger := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.Watch(ctx, trigger); close(done) }()

	select {
	case <-trigger:
	case <-time.After(time.Second):
		t.Fatal("watch event did not trigger a sync")
	}
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-done

	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.tokens) < 4 {
		t.Errorf("expected watches to reconnect, saw %d requests", len(api.tokens))
	}
}

func TestKubernetes_StreamErrors(t *testing.T) {
	api := &fakeAPI{
		watchOut: map[string]string{"/apis/networking.k8s.io/v1/ingresses": "{garbage"},
		status:   map[string]int{"/apis/traefik.io/v1alpha1/ingressroutes": http.StatusNotFound},
	}
	k, _ := newTestKube(t, api)
	trigger := make(chan struct{}, 1)
	if err := k.stream(context.Background(), k.resources[0], trigger); err == nil {
		t.Error("expected decode error")
	}
	if err := k.stream(context.Background(), k.resources[1], trigger); err != errNotFound {
		t.Errorf("expected errNotFound, got %v", err)
	}
}

func TestKubernetes_WatchStopsDuringRetry(t *testing.T) {
	k, _ := newTestKube(t, &fakeAPI{})
	k.retry = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	k.Watch(ctx, make(chan struct{}, 1)) // streams end at EOF, then must exit despite 1h retry
}

func TestNewKubernetes(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	if _, err := NewKubernetes(); err == nil || !strings.Contains(err.Error(), "inside the cluster") {
		t.Errorf("err = %v", err)
	}

	srv := httptest.NewTLSServer(&fakeAPI{})
	defer srv.Close()
	host, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	t.Setenv("KUBERNETES_SERVICE_HOST", host)
	t.Setenv("KUBERNETES_SERVICE_PORT", port)

	dir := t.TempDir()
	old := serviceAccountDir
	serviceAccountDir = dir
	defer func() { serviceAccountDir = old }()

	if _, err := NewKubernetes(); err == nil || !strings.Contains(err.Error(), "CA") {
		t.Errorf("missing CA: err = %v", err)
	}
	if err := os.WriteFile(dir+"/ca.crt", []byte("not a cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewKubernetes(); err == nil || !strings.Contains(err.Error(), "no valid certificate") {
		t.Errorf("bad CA: err = %v", err)
	}

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(dir+"/ca.crt", ca, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/token", []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := NewKubernetes()
	if err != nil {
		t.Fatal(err)
	}
	// Full TLS round trip verified against the service account CA.
	if services, err := k.List(context.Background()); err != nil || len(services) != 4 {
		t.Errorf("TLS list: %d services, err = %v", len(services), err)
	}
	if want := fmt.Sprintf("https://%s", net.JoinHostPort(host, port)); k.baseURL != want {
		t.Errorf("baseURL = %s, want %s", k.baseURL, want)
	}
}

func TestKubernetes_WatchStopsMidStream(t *testing.T) {
	api := &fakeAPI{watchOut: map[string]string{
		"/apis/networking.k8s.io/v1/ingresses":    "hang",
		"/apis/traefik.io/v1alpha1/ingressroutes": "hang",
	}}
	k, _ := newTestKube(t, api)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	k.Watch(ctx, make(chan struct{}, 1))
}
