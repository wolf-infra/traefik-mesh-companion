# Contributing to Traefik Mesh Companion

First off, thank you for considering contributing to Traefik Mesh Companion! It's people like you that make the open-source homelab and infrastructure community so powerful.

## 🤝 How Can I Contribute?

### Reporting Bugs
* Ensure the bug was not already reported by searching on GitHub under Issues.
* If you're unable to find an open issue addressing the problem, open a new one. Be sure to include a title and clear description, as much relevant information as possible, and a code sample or Docker Compose snippet demonstrating the expected behavior that is not occurring.

### Suggesting Enhancements
* Open a new issue with the `enhancement` label.
* Provide a clear and detailed explanation of the feature you want and why it's important.

### Pull Requests
1. Fork the repo and create your branch from `main`.
2. If you've added code that should be tested, add tests.
3. Ensure the test suite passes (`make test`, or `go test ./...`).
4. Format and lint your code (`make fmt lint`; `make init` installs a pre-commit hook that does both).
5. Use [Conventional Commits](#git-commit-messages); CI rejects anything else.
6. Issue that pull request!

---

## 🛠️ Local Development Setup

To develop locally, you will need:
* **Go**, at the version in `go.mod` or newer.
* **golangci-lint** (for `make lint` and the pre-commit hook).
* **Docker** (to test the Docker socket watcher).

1. Clone your fork and enable the git hooks:
   ```bash
   git clone https://github.com/<you>/traefik-mesh-companion.git
   cd traefik-mesh-companion
   make init
   ```
2. Download dependencies:
   ```bash
   go mod download
   ```
3. Run it locally against your Docker daemon. You must configure at least one pipeline, with real credentials: providers read their remote state at startup, so a fake token fails. `DRY_RUN=true` keeps it from writing anything:
   ```bash
   LOG_LEVEL=debug DRY_RUN=true \
   INTERNAL_PROVIDER=netbird \
   NETBIRD_API_TOKEN=your_token \
   NETBIRD_TARGET_IP=100.64.0.5 \
   go run ./cmd/companion
   ```

---

## 🔌 How to Add a New Integration

New DNS or monitoring providers follow [docs/adding-a-provider.md](docs/adding-a-provider.md): what the package must contain, the tests it needs (fake API, contract test, wiring test), and where to register it.

---

## 📝 Styleguides

### Git Commit Messages
Every commit in a pull request must follow [Conventional Commits](https://www.conventionalcommits.org/) (`type(scope): subject`). CI checks this with commitlint, and release-please builds the changelog and the next version from these messages.
* Allowed types: `feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `style`, `perf`, `ci`, `build`, `revert`.
* `feat` bumps the minor version, `fix` the patch; `feat!:` or a `BREAKING CHANGE:` footer marks a breaking change.
* Use the imperative mood ("add feature", not "added feature") and keep the header under 100 characters.
* Reference issues and pull requests after the first line.

### Go Architecture & Style
* All Go code must be formatted using `gofmt`.
* Ensure all HTTP response bodies are properly closed, wrapped in a `defer func()` to satisfy `errcheck` linters.
* **Strict Dry Run Compliance:** All state-mutating actions (POST, PUT, DELETE) *must* be wrapped in the injected `core.Executor.Run()` method. This ensures the `DRY_RUN` flag is globally respected and standardizes our logging output. Never bypass the executor to make direct mutating HTTP calls.
* **No Junk Drawers:** We strictly avoid generic `utils`, `helpers`, or `providers` packages. We use Capability-Driven Vertical Slices. Place code in a domain-specific package that describes *what* it does (e.g., `internal/dns/cloudflare`).