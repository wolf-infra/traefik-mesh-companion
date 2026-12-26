# 0001. Kubernetes discovery uses the standard library, not client-go

- Status: Accepted
- Date: 2026-12-08
- Context PR: #60 (design: `docs/superpowers/specs/2026-12-08-kubernetes-watcher-design.md`)

## Context

`WATCHER=kubernetes` lists and watches two resources: `networking.k8s.io/v1` Ingress and Traefik
`IngressRoute`. It only reads them (RBAC `get/list/watch` on those two resources). Meshpost is a small
single-binary companion: image size and dependency count matter.

## Decision

Talk to the API server with `net/http` and `encoding/json`: in-cluster CA and service-account
token (re-read on every request), `List` on `SYNC_INTERVAL`, and `?watch=1` streams used only as a
trigger for a fresh list.

## Alternatives considered

- **client-go with informers.** The standard tool, with caching and resync built in. It costs about
  15–20 MB of binary and a large, fast-moving dependency tree for two read-only resources.
- **controller-runtime.** Same cost as client-go and more, and built for writing controllers, which Meshpost isn't.

## Consequences

- About 200 lines to own: authentication, a missing CRD (404) handled gracefully, watch reconnects.
- Tested against an httptest fake API (100% coverage) and checked once on kind with the real manifest.
- Gateway API `HTTPRoute` can be added as one more resource without changing the approach.
