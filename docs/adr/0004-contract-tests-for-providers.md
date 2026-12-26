# 0004. Every provider has fake-API tests and a weekly contract test

- Status: Accepted
- Date: 2026-12-12
- Context PRs: #67, #68, #70, #81 · Issue: #71

## Context

Meshpost's providers talk to services we don't control (Cloudflare, NetBird, Uptime Kuma,
gatus-api-bridge). Unit tests against in-memory fakes reached 100% coverage and found many bugs,
but a fake only checks Meshpost against *our idea* of the API. The first contract run against a real
Uptime Kuma found a data-loss bug that every fake-based test had missed (ADR 0003). There is no
budget for paid test infrastructure.

## Decision

Every provider has two layers of tests:

1. **Fake-API tests** (`fake_test.go`, run on every PR): an in-memory fake that copies the real
   API's quirks, 100% coverage, table-driven edge cases.
2. **A contract test** (`contract_test.go`, build tag `contract`), run weekly by
   `.github/workflows/contract.yml`, in the strongest form the provider allows, all free:
   - **Spec**: when the provider publishes an OpenAPI spec (Cloudflare, NetBird),
     `internal/contracttest` checks that the operations Meshpost calls still exist, are not deprecated,
     and still carry the fields Meshpost reads and writes. No account needed.
   - **Container**: when the provider runs as a container (Uptime Kuma, gatus-api-bridge), Meshpost's
     real client runs against it in CI.
   - **Live**: for hosted APIs, a free dedicated test account (#71). Its secrets live in the
     `contract` environment, the test skips when they are missing, and it only creates and removes
     `tmc-ci-*` resources.

A failing scheduled run opens or updates a "Contract tests failing" issue. `docs/adding-a-provider.md`
makes both layers part of the definition of done for new providers.

## Alternatives considered

- **Fakes only.** Fast and free, but blind to API changes, and to quirks we never knew about.
- **Live tests only.** The most realistic, but they need accounts, a domain (Cloudflare) and
  secrets, they can't cover edge cases such as API failures, and they're slow and flaky as a PR gate.
- **Contract tests on every PR.** They depend on external services and secrets, which fork PRs must
  never see. Weekly runs catch upstream changes soon enough.

## Consequences

- Upstream changes surface as an issue within a week, not as a broken deployment.
- Each new provider costs a fake and a contract test (#72–#80 list the plan for each).
- Spec checks only see documented changes. Undocumented behaviour is covered by the container and
  live layers where they exist.
