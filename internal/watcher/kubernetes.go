package watcher

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wolf-361/traefik-mesh-companion/internal/core"
)

// serviceAccountDir holds the in-cluster token and CA (a var so tests can point elsewhere).
var serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

var errNotFound = errors.New("resource type not installed")

// resource is one discoverable Kubernetes kind. HTTPRoute can be added as another entry.
type resource struct {
	kind    string
	path    string
	decode  func(io.Reader) ([]core.Service, error)
	missing atomic.Bool // last list returned 404; used to log transitions once

	// Only List touches these. A kind that listed before and now 404s fails the list for
	// vanishGrace cycles before it counts as uninstalled: a CRD briefly gone must not read as
	// "no routes", which cleanup would act on.
	listed   bool // listed successfully since it last counted as uninstalled
	vanished int  // consecutive 404s since it was listed
}

// vanishGrace is how many cycles a kind that listed before may 404 before it counts as uninstalled.
const vanishGrace = 3

// Kubernetes discovers services from the API server using plain HTTP (no client-go).
type Kubernetes struct {
	baseURL   string
	tokenPath string
	client    *http.Client
	resources []*resource
	retry     time.Duration
}

// NewKubernetes builds an in-cluster client from the pod's service account.
func NewKubernetes() (*Kubernetes, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("KUBERNETES_SERVICE_HOST/PORT not set: WATCHER=kubernetes must run inside the cluster")
	}
	ca, err := os.ReadFile(serviceAccountDir + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("read service account CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("service account CA contains no valid certificate")
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}}
	return newKubernetes("https://"+net.JoinHostPort(host, port), serviceAccountDir+"/token", client), nil
}

func newKubernetes(baseURL, tokenPath string, client *http.Client) *Kubernetes {
	return &Kubernetes{
		baseURL:   baseURL,
		tokenPath: tokenPath,
		client:    client,
		retry:     5 * time.Second,
		resources: []*resource{
			{kind: "Ingress", path: "/apis/networking.k8s.io/v1/ingresses", decode: decodeList[ingressList]},
			{kind: "IngressRoute", path: "/apis/traefik.io/v1alpha1/ingressroutes", decode: decodeList[ingressRouteList]},
		},
	}
}

func decodeList[L interface{ services() []core.Service }](body io.Reader) ([]core.Service, error) {
	var list L
	if err := json.NewDecoder(body).Decode(&list); err != nil {
		return nil, err
	}
	return list.services(), nil
}

// List returns services from every installed resource type. A kind missing since startup (404)
// is skipped; one that vanishes fails the list for vanishGrace cycles first. Any other failure
// fails the whole list so processors never see a partial view.
func (k *Kubernetes) List(ctx context.Context) ([]core.Service, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var services []core.Service
	for _, r := range k.resources {
		body, err := k.get(ctx, r.path)
		if errors.Is(err, errNotFound) {
			if r.listed {
				if r.vanished++; r.vanished <= vanishGrace {
					return nil, fmt.Errorf("list %s: %w after listing fine; skipping this sync in case it comes back (%d/%d)", r.kind, err, r.vanished, vanishGrace)
				}
				slog.Warn("Resource type still missing, treating it as uninstalled; its records may be cleaned up", "kind", r.kind, "syncs", vanishGrace)
				r.listed, r.vanished = false, 0
			}
			k.setMissing(r, true)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", r.kind, err)
		}
		svcs, err := r.decode(body)
		_ = body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode %s list: %w", r.kind, err)
		}
		k.setMissing(r, false)
		r.listed, r.vanished = true, 0
		services = append(services, svcs...)
	}
	return services, nil
}

// Watch streams change events per resource type; each event triggers a full re-list.
// Watches start without resourceVersion, so a reconnect replays ADDED events: harmless,
// it just coalesces into one extra sync.
func (k *Kubernetes) Watch(ctx context.Context, trigger chan<- struct{}) {
	for _, r := range k.resources {
		go func() {
			for {
				err := k.stream(ctx, r, trigger)
				if ctx.Err() != nil {
					return
				}
				if err != nil && !errors.Is(err, errNotFound) {
					slog.Warn("Kubernetes watch interrupted, retrying", "kind", r.kind, "error", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(k.retry):
				}
			}
		}()
	}
	<-ctx.Done()
}

func (k *Kubernetes) stream(ctx context.Context, r *resource, trigger chan<- struct{}) error {
	body, err := k.get(ctx, r.path+"?watch=1&timeoutSeconds=300")
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()

	dec := json.NewDecoder(body)
	for {
		var event struct {
			Type string `json:"type"`
		}
		if err := dec.Decode(&event); err != nil {
			if errors.Is(err, io.EOF) {
				return nil // server-side timeout: reconnect
			}
			return err
		}
		if event.Type == "ERROR" {
			return errors.New("watch returned an ERROR event")
		}
		notify(trigger)
	}
}

// get performs an authenticated GET. The token is re-read every time because
// projected service account tokens rotate.
func (k *Kubernetes) get(ctx context.Context, path string) (io.ReadCloser, error) {
	token, err := os.ReadFile(k.tokenPath)
	if err != nil {
		return nil, fmt.Errorf("read service account token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Accept", "application/json")

	resp, err := k.client.Do(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.Body, nil
	case http.StatusNotFound:
		_ = resp.Body.Close()
		return nil, errNotFound
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
}

// setMissing logs only when a resource type disappears or appears.
func (k *Kubernetes) setMissing(r *resource, missing bool) {
	if r.missing.Swap(missing) == missing {
		return
	}
	if missing {
		slog.Warn("Resource type not installed in the cluster, skipping until it appears", "kind", r.kind, "path", r.path)
	} else {
		slog.Info("Resource type available, discovering it", "kind", r.kind)
	}
}
