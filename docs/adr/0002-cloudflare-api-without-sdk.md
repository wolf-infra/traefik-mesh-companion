# 0002. Call the Cloudflare v4 API directly instead of an SDK

- Status: Accepted
- Date: 2026-12-12
- Context PR: #83

## Context

Meshpost used `cloudflare-go` v0, Cloudflare's legacy SDK. Cloudflare's current SDK is
`cloudflare-go/v6`, generated from their OpenAPI spec. Dependabot never proposes Go major versions,
because each one has a new import path, so Meshpost would have stayed on v0.

Meshpost uses exactly five endpoints: list zones, list DNS records, create, edit (PATCH) and delete a
record. It publishes proxied A/AAAA/CNAME records and decides which records it owns itself.

## Decision

Call those five endpoints with `net/http` (`internal/dns/cloudflare/api.go`, about 150 lines), with
no Cloudflare SDK.

## Alternatives considered

Binary sizes are for linux/amd64, stripped (`-ldflags="-s -w"`), measured on 2026-12-12.

| Option | Binary | Why not |
|---|---|---|
| Stay on `cloudflare-go` v0 | 9.70 MB (all of Meshpost) | Legacy SDK: new API features land in v6 only; a forced migration later |
| `cloudflare-go/v6` (`dns` and `zones` only) | 19.07 MB (all of Meshpost) | Doubles the binary. Even `dns` alone adds 10.5 MB over a plain net/http program. Cloudflare publishes no smaller module: everything is generated into one module with shared reflection-based JSON code |
| `libdns/cloudflare` v0.2.2 (used by Caddy) | +0.13 MB | Proxying cannot be chosen: it only proxies CNAMEs to `*.cfargotunnel.com`, while Meshpost proxies every record. Its "set records" model replaces every record of a name and type, which conflicts with Meshpost's ownership rules. It's about 780 lines, larger than the direct client |
| **Direct `net/http` (chosen)** | **8.52 MB** (all of Meshpost) | Five endpoints to maintain ourselves |

## Consequences

- Smaller binary than before (8.52 MB vs 9.70 MB), and one dependency fewer to keep current.
- Meshpost owns request building, pagination and error decoding. The guards against drift:
  - the fake Cloudflare API (`fake_test.go`) pins Meshpost's behaviour, including pagination, at 100% coverage;
  - the weekly spec contract test (ADR 0004) checks these exact operations and fields against
    `cloudflare/api-schemas`, and fails if one disappears or is deprecated;
  - the live contract test exercises a real test zone once the free account exists (#71).
- No SDK retries. A failed sync is not cached, so the next cycle retries it.
- Revisit if Meshpost needs many more Cloudflare endpoints (for example Tunnel configuration, #77):
  at some point a generated SDK beats hand-written calls. The v6 migration is kept in #83's history.
- For future DNS providers (#72–#80), `libdns` libraries are worth evaluating case by case: small,
  but with the same proxying and ownership questions.
