# 0003. Keep the Uptime Kuma client library, behind an interface

- Status: Accepted
- Date: 2026-12-12
- Context PRs: #68, #81, #82

## Context

After the Cloudflare SDK was replaced by direct calls (ADR 0002), the question was whether to do
the same for Uptime Kuma (`github.com/breml/go-uptime-kuma-client`).

Uptime Kuma has no REST API for monitors, tags or status pages: its web UI and every client use
Socket.io. Meshpost uses 9 client methods.

## Decision

Keep the library. Isolate it behind the `kumaAPI` interface (`internal/monitor/kuma/api.go`), and
fill its one gap (status page groups, see below) with a small HTTP call.

## Alternatives considered

- **Our own Socket.io client.** It would save about **0.85 MB** of binary (7.01 MB vs a 6.16 MB
  net/http + JSON baseline). In exchange we'd reimplement the connection handshake, keep-alive
  pings, matching replies to requests, login with 2FA, and the monitor list Kuma pushes after
  login, against a protocol that isn't documented as a public API. Too much risk and upkeep for
  under 1 MB.
- **Let the library leak through the code (as before #68).** No fakes were possible, so Kuma was
  27% covered and its bugs went unnoticed.

## Consequences

- Library upgrades are cheap: 0.4.2 → 0.9.1 (#82) needed no code changes.
- The library's `GetStatusPage` never returns a page's groups (documented upstream). Meshpost relied on
  it, which wiped status page groups after a restart (found by the contract test, fixed in #81).
  Meshpost now reads the groups from Kuma's public `/api/status-page/<slug>` endpoint, and never saves a
  page whose groups it couldn't read.
- The weekly contract test (ADR 0004) runs Meshpost's client against a real Uptime Kuma v2 container, so
  a library or Kuma change that breaks Meshpost fails a test instead of a deployment.
- Revisit if the library is abandoned or keeps breaking. Only `api.go` would change.
