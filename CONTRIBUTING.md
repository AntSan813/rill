# Contributing to Rill

Thank you for your interest in contributing to **Rill**.

## Prerequisites

Rill runs as one Go server (plus the `rill-access` operator CLI) compiled with CGO (`mattn/go-sqlite3` and static/system `libopus`), serving built React 19 + TypeScript web assets (`frontend/dist`) and local SQLite storage.

- **Go** `1.26+` (pinned release builds use `1.27.1`, see `deployment/build.env`)
- **Node.js** `22.22+` and `npm` (pinned release builds use `22.23.2`)
- **C compiler & Opus headers**: `gcc`, `pkg-config`, and `libopus-dev` (Linux) or `opus` + `pkg-config` (macOS)
- **Python 3.10+** (for `make check` doc verification, deployment tests, and agent-station collector tests)

### Installing Native Dependencies

```bash
# Ubuntu / Debian
sudo apt-get update && sudo apt-get install -y build-essential pkg-config libopus-dev

# macOS (Homebrew)
brew install pkg-config opus
```

## Local Development

```bash
# 1. Copy example config (zero API keys required for preview mode)
cp .env.example .env

# 2. Install and build the frontend
npm ci
npm run build

# 3. Run the Go server on http://127.0.0.1:8768
make dev
```

For hot-reloading frontend work alongside the Go API:

```bash
make dev           # Terminal 1 — Go API on 127.0.0.1:8768
make frontend-dev  # Terminal 2 — Vite dev server on 127.0.0.1:5179
```

## Verification Gates

Install Playwright's Chromium binary once on a fresh machine before running browser tests:

```bash
npx playwright install chromium
```

Run the relevant checks before opening a pull request:

| Command | What It Checks |
|---|---|
| `make check` | Markdown link & anchor integrity (`scripts/check-docs.py`, requires Python 3), `go vet ./...`, and TypeScript `tsc --noEmit` |
| `make test` | Full Go test suite with race detector (`go test -race ./...`) |
| `go test ./...` | Standard Go unit & integration suite (excludes opt-in `-tags=perf` benchmarks) |
| `make test-release` | Python deployment, recovery, backup, and schema portability suite (`deployment/*_test.py`) |
| `make test-collector` | Local coding-agent session collector tests (`scripts/agent-station/test_collector.py`) |
| `make test-web` | Playwright end-to-end browser test suite (requires Chromium installed above; uses closed fixtures with zero paid provider calls) |

## Pull Request Guidelines

1. **Zero live provider calls in tests.** Automated unit, integration, and browser tests must use closed HTTP fixtures and deterministic mocks — never real LLM or TTS endpoints.
2. **Preserve additive SQLite migrations.** Production databases upgrade in place; keep schema additions backward-compatible and verify `make test-release` (including `schema_portability_test.py`).
3. **Preserve Temporal replay determinism.** When modifying `internal/workflows/`, gate behavioral changes with `workflow.GetVersion` and ensure `go test ./internal/workflows` passes all replay histories.
4. **Never commit secrets or real host details.** Keep real API keys in `.env` (gitignored) and use RFC 5737 IPs (`192.0.2.x`, `198.51.100.x`) and RFC 2606 domains (`.example`, `.invalid`) in tests and documentation.
5. **Keep docs links valid.** Run `make docs` (`python3 scripts/check-docs.py`) whenever adding or renaming Markdown files or headings.
