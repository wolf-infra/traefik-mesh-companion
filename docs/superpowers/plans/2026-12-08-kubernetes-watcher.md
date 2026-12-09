# Kubernetes Watcher Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add `WATCHER=kubernetes` (Ingress + IngressRoute discovery) on top of a core router model shared by all processors.

**Architecture:** Watchers emit `core.Service{Name, Hosts, Labels, Routers}`; `Service.Lookup` implements the label hierarchy; a shared DNS selector replaces the per-processor label loops. A generic `watcher.Watcher` loop drives a `Source` (Docker or Kubernetes).

**Tech Stack:** Go 1.26 stdlib (`net/http`, `encoding/json`, `crypto/x509`), existing Docker SDK.

**Spec:** `docs/superpowers/specs/2026-12-08-kubernetes-watcher-design.md`

## Global Constraints

- No new Go module dependencies (no client-go).
- `WATCHER` values: `docker` (default) | `kubernetes`; anything else → exit 1 with error log.
- RBAC: `get/list/watch` on `networking.k8s.io/ingresses` and `traefik.io/ingressroutes` only.
- Never call processors with a partial list: any non-404 list error aborts the sync.
- Router name: `<ns>-<name>` (IngressRoute: `-<i>` suffix only when >1 route), `.` → `-`.
- Service name in Kubernetes: `<ns>/<name>`.

## Review Focus

- Ingress with wildcard host `*.example.com` → host skipped, not sent to DNS. (Task 4 test)
- IngressRoute CRD absent (404) → Ingresses still synced, logged once. (Task 5 test)
- API returns 500 for one kind → processors not called, health false. (Task 5 test)
- Object names containing dots → router name has no dots, so `*`-patterns still match. (Task 4 test)
- Docker container with `mesh.routers.web.managed=false` → host lands in ignored set for DNS. (Task 2 test)

---

### Task 1: Core router model + Lookup + Docker label translation

**Files:**
- Modify: `internal/core/types.go`, Test: `internal/core/types_test.go`
- Create: `internal/traefik/labels.go`, Test: `internal/traefik/labels_test.go`

**Interfaces:**
- Produces: `core.Router{Name string; Hosts, Paths, EntryPoints []string}`,
  `core.Service{Name string; Hosts []string; Labels map[string]string; Routers []Router}`,
  `func (s Service) Lookup(router string, keys ...string) string`,
  `func traefik.ServiceFromLabels(name string, labels map[string]string) core.Service`
  (routers from `traefik.http.routers.<r>.rule`, entrypoints from `.entrypoints` split on `,` and trimmed, routers sorted by name, `Hosts` = deduped union in router order).

- [ ] Tests: Lookup precedence (router `mesh.routers.r.k` > legacy `traefik.http.routers.r.mesh.k` > `mesh.k`; multi-key order per scope; empty router skips router scope); ServiceFromLabels on multi-router labels.
- [ ] Implement; `go test ./internal/core ./internal/traefik` passes at 100%.

### Task 2: Shared DNS selection; NetBird + Cloudflare use it

**Files:**
- Create: `internal/dns/select.go` (package `provider`), Test: `internal/dns/select_test.go`
- Modify: `internal/dns/netbird/client.go`, `internal/dns/cloudflare/client.go` and their tests.

**Interfaces:**
- Produces: `func provider.SelectHosts(services []core.Service, p config.Pipeline, scope string) (active, ignored map[string]bool)`; `scope` is `"internal"` or `"external"`.
- Rules exactly per spec "DNS pipeline selection".

- [ ] Tests: force true/false via `mesh.dns.<scope>`; entrypoints filter; `*` label filter; plain-key filter; managed=false → ignored; host fallback to `svc.Hosts`.
- [ ] Replace both `extractMeshHosts`; delete Cloudflare `filterRegex`/`matchFilter`.

### Task 3: Kuma + Gatus use `svc.Routers`

**Files:** `internal/monitor/kuma/{labels,builder,client}.go`, `internal/monitor/gatus/{labels,client}.go` + tests.

- [ ] Drop both `extractRouters`; local helper `routersOf(svc) []core.Router` returns `svc.Routers` or `[{Name:"default"}]`.
- [ ] `getMeshLabel(svc, r, key)` = `svc.Lookup(r', "kuma."+key, key)` with `r'=""` for `default`.
- [ ] URL from `router.Hosts[0]+router.Paths[0]`, fallback `svc.Hosts[0]`. Gatus delete query uses `url.QueryEscape`.

### Task 4: Kubernetes translation (pure) with JSON fixtures

**Files:** Create `internal/watcher/kubernetes_types.go`, Test `internal/watcher/kubernetes_types_test.go`, `internal/watcher/testdata/{ingresses,ingressroutes}.json`.

**Interfaces:**
- Produces: `type ingressList`, `type ingressRouteList` (decoded API lists), `func (l ingressList) services() []core.Service`, `func (l ingressRouteList) services() []core.Service`.

- [ ] Table-driven over fixtures: multi-host Ingress, wildcard host skipped, hostless dropped, dotted name, entrypoints annotation, `mesh.*` annotation passthrough (non-mesh dropped), IngressRoute single vs multi-route naming, PathPrefix → Paths.

### Task 5: Watcher loop, Docker source, Kubernetes source, config, main

**Files:** `internal/watcher/{watcher,docker,kubernetes}.go` + tests; `internal/config/{config,types}.go` + tests; `cmd/companion/main.go`.

**Interfaces:**
- `type Source interface { List(ctx context.Context) ([]core.Service, error); Watch(ctx context.Context, trigger chan<- struct{}) }`
- `func New(cfg *config.Config, src Source, processors []core.Processor, isHealthy *atomic.Bool) *Watcher`; `(*Watcher).Start(ctx)`, `(*Watcher).SyncAll(ctx)`.
- `func NewDocker() (*Docker, error)`; `func NewKubernetes() (*Kubernetes, error)` (in-cluster env/files; struct fields `baseURL, tokenPath string; client *http.Client` overridable in tests).
- `config.Config.Watcher string`; pipeline defaults per spec table.

- [ ] httptest API server tests: both kinds listed; 404 on ingressroutes → logged once, ok; 500 → error; bearer token re-read per request; watch event → trigger.
- [ ] Watcher test: list error → healthy false, processors not called.
- [ ] Config tests for defaults per watcher and invalid value.

### Task 6: Deployment, README, template note

- [ ] `deploy/kubernetes/traefik-mesh-companion.yaml` per spec.
- [ ] README: Kubernetes quick start, `WATCHER`, filter defaults table, RBAC, `mesh.dns.*`.
- [ ] `homelab-k3s-template/docs/05-remote-access.md`: replace the "left out" paragraph with how to enable.
- [ ] `go vet ./... && go test -race -cover ./...` green; build image size check if Docker available.
