# Adding a provider

A provider is done when it has all of the following. NetBird and Cloudflare (DNS), Gatus and
Uptime Kuma (monitoring) are the reference implementations.

1. **Code**: `internal/dns/<name>` or `internal/monitor/<name>`, implementing `core.Processor`
   (plus `Init` for DNS or `SyncState` for monitors), configured by environment variables,
   wired in `buildProcessors` (`cmd/meshpost/main.go`) and documented in the README.
   - Reuse the shared helpers: `provider.SelectHosts`, `GroupByZone`, `IsAddressRecord` for DNS,
     and `monitor.Routers`, `monitor.URL` for monitors.
   - `LoadConfig` returns an error naming the variable when a setting is missing or unreadable
     (read booleans, numbers and durations with `config.Env`), and `New` returns it, so a
     selected provider never starts half-configured. `New` logs one INFO line with the
     effective settings, never secrets.
   - Only touch what Meshpost owns (target match, a comment/description tag, or a TXT registry).
   - `DRY_RUN` writes nothing; `Process` returns errors so a failed sync is retried.
2. **Fake-API tests** (`fake_test.go` + `client_test.go`): an in-memory fake that behaves like the
   real API, including its quirks (pagination, "exists" answers, fields it does not store).
   100% coverage, table-driven, every function tested with its edge cases.
3. **Contract test** (`contract_test.go`, `//go:build contract`), run weekly by
   `.github/workflows/contract.yml`, in whichever of these forms the provider allows:
   - **Spec**: if the provider publishes an OpenAPI spec, check with `internal/contracttest` that
     the operations Meshpost calls exist, are not deprecated, and still carry the fields Meshpost uses.
   - **Container**: if the provider runs as a container, start it as a service in the workflow
     and run Meshpost's real client against it.
   - **Live**: for hosted APIs, a free dedicated test account. Credentials go in the `contract`
     environment, the test skips when they are missing, every resource it creates is named
     `tmc-ci-*`, and it removes `tmc-ci-*` leftovers before and after running.
4. **Wiring test**: a case in `cmd/meshpost/main_test.go` (`TestBuildProcessors`).

Run the contract tests locally with `go test -tags contract -run Contract ./...` and the
environment variables named in each `contract_test.go`.
