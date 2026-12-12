# Contributor & Agent Guide

Rill is a self-hosted Go + SQLite (Write-Ahead Logging, WAL) + React 19/TypeScript audio newsroom with optional Temporal durable production workflows.

## Architecture Overview

- **`cmd/rill`** — Main HTTP server serving both the `/v1` API and the built React SPA (`frontend/dist`), plus background feed acquisition, editorial preparation, and optional Temporal worker lifecycle.
- **`cmd/rill-access`** — Local operator CLI for creating/revoking accounts, issuing invite codes, marking test traffic, and inspecting or toggling production controls.
- **`cmd/story-judge-eval`** — Offline frozen-input evaluation and multi-model writer/judge bake-off harness (supports zero-key `-dry-run` and budget-capped `-live` runs).
- **`cmd/decision-eval`** — Offline evaluation harness for classification and story-matching models against human-labeled checklists.
- **`cmd/baseline`** — Deterministic replay probe for editorial curation algorithms.
- **`internal/`** — Core Go packages:
  - `acquisition`, `acquisitionurl`, `feeds`: RSS/Atom, `robots.txt`-compliant website, Bluesky DID, and fuller-article connectors with SSRF-safe public socket dialing.
  - `editorial`, `curation`, `domain`: Evidence ingestion, event/storyline matching, Producer Briefs, Story Judge v6, length planning, dialogue drafting, and checker review.
  - `providers`, `usage`: Multi-provider LLM/TTS adapters (Gemini, OpenAI, Anthropic, OpenRouter/OpenAI-compatible, zero-key `preview`/`none`), shared request pacing, and micro-USD weekly budget admission.
  - `audio`, `audio/opus`: `spoken-numbers-v3` speech normalization, PCM voice-map generation, and native CGO 32 kbps VBR Opus MP4 encoding.
  - `workflows`: Temporal durable `StationPreparation` and child `Dialogue` workflows with effect receipts and replay-verified versioning.
  - `store`: SQLite WAL persistence, additive-only schema evolution, listener telemetry, and daily insight rollups.
  - `api`, `auth`, `advertising`, `analytics`, `insights`, `plans`, `mail`, `config`, `background`: HTTP handlers, invited-account auth, optional sponsor/IMA/AdSense policies (disabled by default), and 41-metric Admin Insights.
- **`frontend/`** — React 19 + TypeScript + Vite 8 + Tailwind CSS 4 web player ("Sleeve"), station Studio, Admin Insights, interactive `@xyflow/react` pipeline lineage map, and Playwright end-to-end test suite.
- **`deployment/`** — Systemd units, nginx templates, SOPS-optional deployment scripts, blue/green host promotion, SQLite/Temporal backups, and 600+ Python operational tests.
- **`scripts/`** — Release packaging (`release.py`), doc-link checker (`check-docs.py`), Playwright shard check (`check-browser-shards.py`), and local coding-agent session collector (`agent-station/`).

## Key Commands

```bash
# Quickstart & local run (zero API keys needed; uses preview text + browser speech)
cp .env.example .env
npm ci && npm run build
make dev                              # http://127.0.0.1:8768

# Validate configuration without starting the server or calling providers
go run ./cmd/rill -check-config

# Verification gates
make docs                             # Verify all Markdown links and anchors
make vet                              # go vet ./...
go test ./...                         # Standard Go suite (excludes -tags=perf)
make test                             # Full Go race-detector suite (go test -race ./...)
npm run typecheck && npm run build    # TypeScript check + production Vite bundle
make test-release                     # Deployment, backup & schema portability tests
make test-collector                   # Agent-station collector tests
make test-shards                      # Verify Playwright 4-shard partitioning
make test-web                         # Playwright E2E suite (closed local fixtures)
```

## Engineering Conventions

1. **Zero live external calls in automated tests.** Every Go, Python, and Playwright test must run offline against local fixtures and deterministic mocks.
2. **Environment variables keep `FINALFM_*` compatibility.** Internal configuration keys use `FINALFM_*` (with `RILL_PUBLIC_ORIGIN` and `RILL_PUBLIC_CONTACT` also accepted where documented). Never store API keys in SQLite or commit real credentials.
3. **Preserve Temporal replay determinism.** Use `workflow.GetVersion` for any change in `internal/workflows/` and verify `go test ./internal/workflows` against `internal/workflows/testdata/legacy-*.json`.
4. **Preserve additive SQLite schema compatibility.** Every DDL constant in `internal/store/*.go` must end with a semicolon (`;`) so `deployment/schema_portability_test.py` and `deployment/export_editorial_test.py` parse all tables cleanly.
5. **Keep Temporal workflow histories private and compact.** Pass opaque IDs and bounded status codes across workflow/activity boundaries — never prompts, raw source text, credentials, or audio bytes.
6. **Keep docs synchronized.** Run `python3 scripts/check-docs.py` after any documentation edit.
