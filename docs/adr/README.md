# Architecture Decision Records

Short records of significant decisions: the context, what was decided, what else was considered,
and what it costs. A decision is changed by adding a new ADR that supersedes the old one, not by
editing history.

| # | Decision | Status |
|---|---|---|
| [0001](0001-kubernetes-discovery-without-client-go.md) | Kubernetes discovery uses the standard library, not client-go | Accepted |
| [0002](0002-cloudflare-api-without-sdk.md) | Call the Cloudflare v4 API directly instead of an SDK | Accepted |
| [0003](0003-keep-the-uptime-kuma-client-library.md) | Keep the Uptime Kuma client library, behind an interface | Accepted |
| [0004](0004-contract-tests-for-providers.md) | Every provider has fake-API tests and a weekly contract test | Accepted |

New ADR: copy the structure of an existing one, take the next number, add it to this table.
