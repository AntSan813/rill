# Development and maintenance

## Code map

| Area | Responsibility |
| --- | --- |
| `cmd/rill`, `cmd/rill-access`, `cmd/baseline` | Service startup, account/production operations and repeatable algorithm probes. |
| `internal/api` | HTTP contracts; handlers grouped by stories, shows, sources, recordings, stations and listeners. `api.go` owns routing and shared response/body handling. |
| `internal/acquisition`, `feeds`, `curation` | Connector registry, RSS/Atom transport, report classification and development decisions. |
| `internal/acquisitionurl` | Pure public-network URL/address policy shared by source validation and guarded RSS transport. |
| `internal/editorial` | Selection, source-linked context, dialogue/review and contextual segues through provider interfaces. |
| `internal/auth` | Invited-account sessions and authorization boundaries. |
| `internal/analytics` | Pure UTC-window, audience, publication, onboarding and usage aggregates. Store readers supply persisted provenance; APIs apply access and current process observations. |
| `internal/advertising` | Audio/display placement policy, validation and effective-plan resolution; no editorial inventory or commercial measurement. |
| `internal/audio`, `providers`, `usage` | Shared recording jobs, vendor transports and immutable per-attempt cost estimates. |
| `internal/store`, `domain` | SQLite persistence, migrations and common types. |
| `scripts/agent-station` | Explicit-path local Codex collector, reviewed export/delivery and fictional protocol fixtures. |
| `frontend/src/lib/models.ts` | Shared station/story/API types; legacy wire names remain compatible. |
| `frontend/src/lib/http.ts` | Actor headers, errors, listener identity and native recording URLs. |
| `frontend/src/lib/api.ts`, `listener-api.ts`, `finite-api.ts` | Station, listener and finite coverage/preparation request methods. |
| `frontend/src/hooks` | Persistent playback, bounded preparation, feed polling, preferences, independent onboarding and measured listening. |
| `frontend/src/components` | Studio, station editors, listener settings and Admin inspection. |

Editorial services depend on provider interfaces. Published evidence, casts, snapshots and recordings are immutable. Metadata reads and settings saves never generate voices. Normal listening prepares the active story, up to two server-selected successors and an optional short host segue.

## Checks

Use `scripts/go.sh` for the installed or local Go toolchain/caches. `make check` validates documentation links, Go vet and TypeScript. `make test` runs the Go race suite; `make test-web` runs browser fixtures; `make build` builds the frontend and server. Build replacement is atomic so an existing process can continue until explicitly restarted.

Audio builds and tests require cgo, `pkg-config` and the reference Opus development library. On Debian/Ubuntu, install them with `sudo apt-get install build-essential pkg-config libopus-dev`. Release builds link `libopus.a` statically and record its version and SHA-256 in the manifest; the deployed host needs no Opus package or encoder subprocess. Providers continue returning PCM. The `WriteOpusRecordings` constant in `internal/audio/audio.go` selects WAV writes for Release A and Opus MP4 writes for Release B; only 24/48 kHz PCM uses Opus, while other supported rates retain WAV.

`make test-collector` runs the local session collector's Python fixtures. It is part of `make ci`; it reads fictional records and makes no live ingestion or provider request.

Browser checks use fictional news, synthetic silence and local transport fixtures. Local runs default to up to four available CPU workers and failure screenshots. Record a full trace explicitly when diagnosing a case: `npm run test:e2e -- --grep "case name" --trace=retain-on-failure`. Set `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` for an installed Chromium. When changing playback or the shared HTTP client, cover active/standalone audio, cancellation, pinned cache URLs, preferences and station ownership. When changing layout, inspect desktop/mobile themes and document overflow. Live provider trials are separate, bounded and recorded with observed costs; transport tests do not prove voice personality or factual correctness.

## Documentation tools

| Command | Purpose |
| --- | --- |
| `python3 scripts/check-docs.py` | Check repository Markdown destinations and heading anchors. |
| `python3 scripts/check-vault.py` | Check local Obsidian links, native drawings and preview consistency. |
| `python3 scripts/export-research.py --include-planning` | Export private research and product specifications for repository reference. |
| `python3 scripts/curation-diagram.py --output <directory>` | Generate native implementation and target-experience drawings. |
| `node scripts/render-diagrams.mjs <directory>` | Validate SVG text bounds and render portable PNG previews. |

The vault is not a CI dependency. Diagram previews and app captures distinguish implemented behavior, design fixtures and research proposals.

## References

- [Architecture](architecture.md)
- [Playback contracts](curation/queue.md)
- [Release and recovery](deployment.md)
