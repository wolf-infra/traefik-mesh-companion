# Kubernetes discovery source — design

## Why

`homelab-k3s-template` runs K3s (containerd, no Docker socket). TMC can only discover services
through the Docker socket, so the template leaves it out. Goal: TMC runs in-cluster, discovers
`Ingress` / `IngressRoute`, and feeds the same processors (NetBird, Cloudflare, Kuma, Gatus).

## Goals / non-goals / anti-goals

- Goals: `WATCHER=docker|kubernetes` (one at a time, default `docker`); Ingress + IngressRoute
  discovery; internal-by-default, opt-in external; reference manifests; README.
- Non-goals: Gateway API `HTTPRoute` (later: one more `Router` producer); running both watchers
  at once; Helm chart; reading the Traefik LB IP from the cluster.
- Anti-goals: touching certificates; client-go (+15–20 MB); any RBAC beyond `get/list/watch` on
  ingresses + ingressroutes; pushing a *partial* service list to processors (cleanup would
  delete live records).

## Approaches considered

1. Kubernetes watcher synthesizes fake `traefik.http.routers.*` labels, processors unchanged. Cheap,
   but keeps four copies of label-parsing in the processors and makes Kubernetes pretend to be Docker.
2. Teach the filters to accept plain (non-router) keys. Fixes exposure, keeps the duplication.
3. **Chosen (by Luc): normalize in core.** Watchers emit structured routers; one shared
   lookup implements the label hierarchy; processors iterate routers.

## Core model

```go
type Service struct {
    Name    string            // Docker: container name. Kubernetes: "<ns>/<name>"
    Hosts   []string          // union of router hosts (fallback for host-less routers)
    Labels  map[string]string // Docker labels / Kubernetes "mesh.*" annotations
    Routers []Router
}
type Router struct {
    Name        string   // Docker: label router name. Kubernetes: "<ns>-<name>[-<i>]", dots → "-"
    Hosts       []string
    Paths       []string
    EntryPoints []string
}
// Lookup: router scope first (mesh.routers.<r>.<key>, legacy traefik.http.routers.<r>.mesh.<key>),
// then service scope (mesh.<key>). With several keys, each scope tries them in order.
func (s Service) Lookup(router string, keys ...string) string
```

`Router.Rule` is gone: watchers parse once (`traefik.ParseRule`), processors read `Hosts`/`Paths`.
Docker label → Service translation moves to `traefik.ServiceFromLabels` (also used by tests).

## DNS pipeline selection (shared by NetBird + Cloudflare)

Per router, in order:
1. `Lookup(r, "dns.<internal|external>")` = `true`/`false` → force include / exclude.
2. Else, if the pipeline has a filter label **and** value → include iff the value matches
   (comma list, substring — same as today). Filter label resolution:
   `traefik.http.routers.*.entrypoints` → `Router.EntryPoints`; other `*` patterns → label with
   `*` = router name; plain keys → service label.
3. Else include.
Included routers with `Lookup(r, "managed") == "false"` go to the *ignored* set (protected from
cleanup), as today.

Defaults:

| | Docker | Kubernetes |
|---|---|---|
| internal filter label | *(none)* | *(none)* |
| external filter label / value | `traefik.http.routers.*.entrypoints` / `https` | `mesh.dns.external` / `true` |

Internal default label becomes empty: NetBird never applied a filter, so this keeps today's
behavior; setting `INTERNAL_FILTER_LABEL` now actually filters. Kubernetes: everything is internal,
`mesh.dns.external: "true"` opts a host into Cloudflare (this is the already-documented
`mesh.dns.external` key, not a new `mesh.expose`).

## Kubernetes source

- In-cluster only: `KUBERNETES_SERVICE_HOST/PORT`, CA `ca.crt`, token re-read per request.
  Stdlib `net/http` + `encoding/json`, ~150 lines.
- `List`: `GET /apis/networking.k8s.io/v1/ingresses`, `GET /apis/traefik.io/v1alpha1/ingressroutes`.
  404 → kind missing, logged once (and once when it appears), skipped. Any other error → whole
  list fails, health goes red, processors are not called.
- Watch: one goroutine per kind, `?watch=1&timeoutSeconds=300` without resourceVersion; any
  event = coalesced trigger (chan cap 1) for a full re-list. Reconnect with backoff. The
  `SYNC_INTERVAL` list remains the source of truth.
- Translation:
  - Ingress → one router `<ns>-<name>`, hosts = `spec.rules[].host` (deduped, wildcards
    skipped), entrypoints = `traefik.ingress.kubernetes.io/router.entrypoints`.
  - IngressRoute → one router per `spec.routes[]` (suffix `-<i>` only if >1 route),
    hosts/paths from `traefik.ParseRule(match)`, entrypoints = `spec.entryPoints`.
  - Labels = annotations with prefix `mesh.`. Objects without hosts are dropped.
- No IngressClass filter (template only runs Traefik). Add `INGRESS_CLASS` when needed.

## Watcher

`watcher.Watcher` owns the loop (ticker + trigger channel + health flag). A `Source`
(`List(ctx)`, `Watch(ctx, trigger)`) is Docker or Kubernetes. Docker's event stream now
reconnects after errors instead of going silent.

## Deployment

`deploy/kubernetes/traefik-mesh-companion.yaml`, same style as the template's `rack-led.yaml`:
Namespace, ServiceAccount, ClusterRole (`get/list/watch` ingresses + ingressroutes),
ClusterRoleBinding, single-replica `Recreate` Deployment (non-root uid 1000, read-only root fs,
no privilege escalation, drop ALL caps, RuntimeDefault seccomp), readiness = `/companion -health`.
Env: `WATCHER=kubernetes`, `INTERNAL_PROVIDER=none` (AdGuard + NetBird nameserver group already
resolve names), `KUMA_COORDINATOR_MODE=server`; tokens via `envFrom` a Secret
(SOPS `*.sops.yaml` in the template). `NETBIRD_TARGET_IP` stays a configured value.

## Behavior changes in Docker mode (deliberate, all already documented in README)

- `mesh.routers.<r>.managed` and `mesh.managed` now also apply to DNS (README: "ignore this
  router for all pipelines"); the legacy `traefik.http.routers.<r>.mesh.managed` now also
  applies to Kuma.
- `mesh.dns.internal` / `mesh.dns.external` are now honored.
- Routers are processed in sorted order (was map order).

## Left to the builder

Fixture shape, log wording, backoff constants, exact test layout.
