# Changelog

## 2.1.0 (2026-12-26)

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Features
* feat: rename to Meshpost by @wolf-361 in https://github.com/studiodrave/meshpost/pull/129
### Build and CI
* ci: build on studiodrave workflows, publish arm64 and the old image path by @wolf-361 in https://github.com/studiodrave/meshpost/pull/127


**Full Changelog**: https://github.com/studiodrave/meshpost/compare/v2.0.0...v2.1.0

## 2.0.0 (2026-12-25)

<!-- Release notes generated using configuration in .github/release.yml at main -->

## What's Changed
### Breaking Changes (see "Upgrading" in the README)
* fix!: coordinator auth, DRY_RUN parsing, quick start filter by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/91
* fix(dns)!: keep dual-stack records, fail on missing credentials, periodic resync by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/96
* feat(dns): only touch DNS records this instance owns (DNS_OWNER) by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/104
* fix!: strict config validation, exact filter matching, startup summary by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/105
* fix: delay cleanup deletions and hold mass deletions by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/106
* fix(config)!: default EXTERNAL_FILTER to websecure by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/120
* fix!: parse label booleans strictly and honour managed consistently by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/122
### Features
* feat: Kubernetes discovery source (WATCHER=kubernetes) by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/60
* feat(kuma): first-run setup with KUMA_AUTOSETUP by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/90
### Bug Fixes
* test(dns): full NetBird and Cloudflare coverage; fix retry, zone and record-type bugs by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/67
* test(monitors): full Gatus and Kuma coverage; fix connect, status page and duplicate bugs by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/68
* fix: startup panic, SYNC_INTERVAL, rule parsing and traefik.enable; test main by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/70
* test: weekly contract tests; fix Kuma status page groups by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/81
* fix(kuma): read status pages fresh and serialize page saves by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/95
* fix: Gatus endpoint ownership, Docker watcher gaps, graceful shutdown by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/97
* fix(kuma): reconnect after a lost connection, one coordinator, no duplicate monitors by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/98
* fix(kuma): write nothing in dry run, warn once when unreachable by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/123
* fix(kuma): preview a fresh Kuma in dry run instead of retrying by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/126
### Dependencies
* build(deps): bump github.com/breml/go-uptime-kuma-client from 0.3.0 to 0.3.3 by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/51
* build(deps): bump golang from 1.26.2-alpine to 1.26.3-alpine by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/50
* build(deps): bump golang from 1.26.3-alpine to 1.26.6-alpine by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/59
* chore(deps): Dependabot updates + security advisories by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/61
* build(deps): bump actions/checkout from 6 to 7 by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/55
* build(deps): bump golang.org/x/net from 0.52.0 to 0.55.0 in the go_modules group across 1 directory by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/56
* build(deps): bump github.com/breml/go-uptime-kuma-client from 0.3.3 to 0.4.2 by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/58
* build(deps): bump github.com/cloudflare/cloudflare-go from 0.116.0 to 0.117.0 by @dependabot[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/52
* build(deps): migrate from docker/docker to moby/moby/client by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/62
* build(deps): bump go-uptime-kuma-client from 0.4.2 to 0.9.1 by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/82
* chore: Configure Renovate by @renovate[bot] in https://github.com/wolf-infra/traefik-mesh-companion/pull/84
* refactor(cloudflare): drop the SDK, call the v4 API directly (8.5 MB binary) by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/83
### Build and CI
* ci: release with release-please; drop badge bot commits by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/63
* ci: use GitHub-generated release notes by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/65
* ci: check Conventional Commits on pull requests by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/66
* ci: release-please uses the release environment and a scoped bot token by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/101
* ci: toolchain from go.mod, lint contract files, weekly govulncheck by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/94
* test: select NetBird explicitly in TestRunWaitsForAnInFlightSync by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/103
* ci: list breaking changes first in release notes by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/125
### Docs
* Chore/readme by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/48
* docs: complete the configuration reference and refresh CONTRIBUTING by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/92
* docs: 2.0 README, dry-run quick starts and a runnable Kubernetes manifest by @wolf-361 in https://github.com/wolf-infra/traefik-mesh-companion/pull/107

## New Contributors
* @renovate[bot] made their first contribution in https://github.com/wolf-infra/traefik-mesh-companion/pull/84

**Full Changelog**: https://github.com/wolf-infra/traefik-mesh-companion/compare/v1.2.1...v2.0.0
