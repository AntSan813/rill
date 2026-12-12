<p align="center">
  <img src="docs/images/logo.svg" alt="Rill — Your world, in conversation." width="920" />
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-f7c04a?style=flat-square" alt="License: MIT" /></a>
  <img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+" />
  <img src="https://img.shields.io/badge/React%2019-TypeScript-61DAFB?style=flat-square&logo=react&logoColor=1b1422" alt="React 19 + TypeScript" />
  <img src="https://img.shields.io/badge/Storage-SQLite%20WAL-8fe0b0?style=flat-square&logo=sqlite&logoColor=1b1422" alt="SQLite WAL" />
  <img src="https://img.shields.io/badge/Workflows-Temporal-b9a6ff?style=flat-square" alt="Temporal Workflows" />
  <img src="https://img.shields.io/badge/Tests-7%2C400%2B-ff94a8?style=flat-square" alt="7,400+ Automated Tests" />
</p>

<p align="center">
  <strong>Your world, in conversation</strong> — an open-source, self-hosted AI audio newsroom with grounded multi-host scripts, durable Temporal workflows, multi-provider LLM &amp; TTS routing, and an offline model bake-off harness.
</p>

<p align="center">
  <img src="docs/images/listen-stage-dark.png" alt="Rill Listen stage showing the unified radial grooved-disc player, multi-source headline, live host caption, and Up next queue" width="100%" />
</p>

---

## Why Rill?

Most AI audio generators read summaries off a single prompt and hope for the best. Rill is engineered as a verifiable, self-hosted broadcast newsroom:

- **Grounded, not hallucinated.** Every spoken turn cites immutable source report IDs from RSS (Really Simple Syndication), `robots.txt`-compliant website scrapers, or Bluesky DID (Decentralized Identifier) feeds. An independent checker LLM (Large Language Model) reviews every draft against the frozen evidence bundle — allowing at most one bounded corrective revision — before TTS (Text-to-Speech) audio is ever synthesized.
- **Durable &amp; cost-bounded.** Optional [Temporal](https://temporal.io/) workflows orchestrate station preparation and script production with effect receipts and durable backoff sleeps across HTTP `429` rate limits, upstream outages, and weekly micro-USD budget caps — without losing completed stages, double-billing, or putting prompts/audio in workflow history.
- **Provider-agnostic &amp; empirically testable.** Route Gemini, OpenAI, Anthropic, or OpenRouter independently across seven editorial operations and host voices, then benchmark candidate writers offline on frozen production snapshots (`cmd/story-judge-eval`) before touching live listeners.

---

## 60-Second Quickstart (Zero API Keys Required)

Rill ships with zero-key `auto` defaults: when no API keys are present, it automatically runs in `preview` text mode (`source-excerpts-v1`, visibly distinct from AI dialogue) with browser `window.speechSynthesis` playback, an embedded SQLite WAL (Write-Ahead Logging) database, and three public default RSS feeds.

### Option A — Docker Compose (Recommended)

```bash
git clone https://github.com/AntSan813/rill.git
cd rill
docker compose up
```

Open **[http://127.0.0.1:8768](http://127.0.0.1:8768)** and press **Play** on *The AI Signal*.

To include a local Temporal dev server alongside Rill (Temporal UI on `:8233`):

```bash
FINALFM_TEMPORAL_ENABLED=true \
FINALFM_TEMPORAL_ADDRESS=temporal:7233 \
FINALFM_TEMPORAL_NAMESPACE=default \
FINALFM_TEMPORAL_TLS=false \
docker compose --profile temporal up
```

### Option B — Native Build

Rill compiles a single Go binary with CGO (`mattn/go-sqlite3` and native `libopus` for 32 kbps VBR (Variable Bitrate) Opus MP4 encoding) serving the compiled React 19 bundle.

**Prerequisites:** Go `1.26+`, Node.js `22.12+`, `gcc`, `pkg-config`, and `libopus-dev`.

```bash
# Ubuntu / Debian
sudo apt-get update && sudo apt-get install -y build-essential pkg-config libopus-dev

# macOS (Homebrew)
brew install pkg-config opus
```

Build and start locally:

```bash
cp .env.example .env
npm ci && npm run build
go run ./cmd/rill
```

Want an instant offline preview with zero network requests? Seed the bundled synthetic demo snapshot:

```bash
go run ./cmd/rill -refresh-interval 0 -seed fixtures/source-snapshot.json
```

### Enabling AI Writers &amp; Studio Voices

1. Edit `.env` and add one or more provider keys (`GEMINI_API_KEY`, `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, or `FINALFM_PROVIDER_KEY_OPENROUTER`).
2. Validate your configuration offline without calling any provider or starting the server:
   ```bash
   go run ./cmd/rill -check-config
   ```
3. Restart Rill and open **Admin → AI** to assign providers, models, thinking-effort levels, rate pacing, and weekly dollar budgets per operation.

---

## Architecture &amp; Durable Production Pipeline

<p align="center">
  <img src="docs/images/architecture.svg" alt="Rill two-band system architecture and Temporal durable production pipeline" width="100%" />
</p>

- **Single-process Go + SQLite WAL core:** Serves the `/v1` HTTP API, progressive-enhancement SSR (Server-Side Rendering) public pages, and built React SPA from one binary over SQLite (`_journal_mode=WAL&_foreign_keys=on&_txlock=immediate`, 110 tables, additive-only migrations).
- **SSRF (Server-Side Request Forgery)-hardened acquisition:** Outbound RSS, website, fuller-article, Bluesky, and admin-configured provider requests pass through a public-socket dialer that validates resolved IPs at connect time and enforces `robots.txt` and per-host intervals.
- **Deterministic audio &amp; voice maps:** `spoken-numbers-v3` normalizes currency, percentages, and ranges while protecting URLs and code tokens; native CGO `libopus` encodes 32 kbps mono VBR Opus inside MP4 containers with edit-list pre-skip trimming and PCM (Pulse-Code Modulation) sample-level voice maps that drive the radial grooved-disc stage.
- **Clean Temporal boundary:** `StationPreparation` (`rill.station-preparation.v1`) spawns child `Dialogue` (`rill.dialogue.v1`) workflows running `draft → optional length cut → checker review → ≤1 bounded revision → re-review`, followed by `RecordPublication`. Only opaque operation IDs, deadlines, and bounded status codes enter Temporal history — scripts, prompts, API keys, and audio stay local. Replay compatibility is verified with `worker.NewWorkflowReplayer` across six historical workflow captures.

---

## Multi-Provider Routing &amp; Weekly Budgets

Rill decouples **7 text operations** (`writer`, `reviewer`, `grouping`, `segue`, `assistant`, `matcher`, `judge`) plus **host voices (`speech`)**, each with independent model selection, thinking-effort (`none` / `low` / `medium` / `high`), request pacing, and micro-USD pre-dispatch budget admission:

| Provider | Text Roles (7 ops) | Host Voices (TTS) | Structured Output &amp; Guardrails | Environment Variable |
| --- | --- | --- | --- | --- |
| **Anthropic** | All 7 roles | — | Native Messages API structured output + thinking token metering | `ANTHROPIC_API_KEY` |
| **OpenAI** | All 7 roles | Multi-voice PCM TTS | Responses API strict JSON Schema + reasoning effort | `OPENAI_API_KEY` |
| **Gemini** | All 7 roles | Native 2-speaker TTS | Structured JSON + Google `RetryInfo` / `Retry-After` pacing | `GEMINI_API_KEY` |
| **OpenRouter / Compatible** | All 7 roles | — | `require_parameters: true`, `data_collection: deny`, optional ZDR (Zero Data Retention), live model catalog | `FINALFM_PROVIDER_KEY_OPENROUTER` |
| **Zero-Key Preview** | Cited excerpts | Browser speech | `source-excerpts-v1` offline preview; zero external API calls | *(none required)* |

Every paid attempt reserves estimated micro-USD against per-station and **Shared** weekly caps (`internal/usage/`) and honors a persisted **Production Stop** kill switch (`Admin → Usage limits` or `cmd/rill-access -stop-production`).

---

## Offline Frozen-Input Eval &amp; Model Bake-Off (`cmd/story-judge-eval`)

Before switching production models or editing prompts, Rill replays frozen production `DialogueSpec` snapshots through the **exact production `draft → cut → checker → revision` Go code path** against an isolated SQLite usage ledger and hard `-budget-usd` allowance — without touching live data or publishing audio.

### Try It Now (Zero API Keys, Zero Network)

```bash
go run ./cmd/story-judge-eval \
  -mode writer \
  -inputs cmd/story-judge-eval/testdata/writer-inputs.json \
  -out /tmp/rill-eval-dry-run \
  -dry-run
```

### Run a Live Multi-Model Bake-Off

```bash
go run ./cmd/story-judge-eval \
  -mode writer \
  -inputs /path/to/frozen-inputs.json \
  -comparison /path/to/writer-variants.json \
  -pricing /path/to/confirmed-prices.json \
  -out /path/to/new-results \
  -live -budget-usd 2 -transcripts
```

### Real Production Eval Findings

#### 1. 55-Story Frozen-Input Writer Bake-Off (Fixed GPT-6.1 Sol Checker)

| Writer Model &amp; Effort | Checker Pass Rate | Cost / Published Story\* | Key Finding |
| --- | ---: | ---: | --- |
| **Claude Sonnet 5.5 (`low`)** | **76% (42/55)** | **$0.091** | Highest pass rate; 40% cheaper than default effort; preferred by blind judges |
| Claude Sonnet 5.5 (`default`) | 67% (37/55) | $0.150 | Higher spend and more checker rejections than `low` |
| Claude Haiku 5.5 (`low`) | 65% (36/55) | $0.040 | Natural radio cadence, but ~2.2–2.5× more minor factual/attribution slips |
| DeepSeek V4.1 Flash (`low`) | 56% (31/55) | $0.056 | Zero unusable drafts, but below accuracy bar |
| GLM-5.3 (`low`) | 36% (20/55) | $0.113 | High creative-writing leaderboard rank did not transfer to grounded accuracy |
| Qwen3.8-27B (`low`) | 36% (20/55) | $0.124 | Low pass rate inflated total cost past Sonnet |

<sub>\*Total writer + checker spend divided by published stories. Because every rejected draft pays both writer and checker calls, **pass rate drives cost more than per-token price**.</sub>

#### 2. 91-Story Prompt Rewrite — Catching Goodhart's Law Offline

Rewriting the writer and checker prompts on **91 frozen production inputs** lifted checker pass rate from **52/91** (production) to **84/91** with comparable factual accuracy. Yet a blind radio-feel audit still preferred the existing production hosts **124–58**. The rewrite was left unmerged — demonstrating why frozen-input replay paired with blind audits prevents proxy-metric regressions from reaching listeners.

See [docs/research/writer-model-comparison.md](docs/research/writer-model-comparison.md) and [docs/research/decision-model-comparison.md](docs/research/decision-model-comparison.md) for the full methodology, SHA-256 dataset pinning, and `-mode judge` / `cmd/decision-eval` workflows.

---

## Product Tour

<table>
  <tr>
    <td width="50%" valign="top">
      <strong>Transcript &amp; Source Citations (Dark)</strong><br />
      Alternating Mara &amp; Jules dialogue turns synced to playback with clickable original source reporting.<br /><br />
      <img src="docs/images/transcript-sources-dark.png" alt="Transcript and Sources drawer showing alternating Mara and Jules turns and cited source links" width="100%" />
    </td>
    <td width="50%" valign="top">
      <strong>Stations → Studio (Light Mist Theme)</strong><br />
      Producer Briefs, airtime weights, 4 presentation formats (Conversation, Explainer, Quick take, Host critique), and host voices.<br /><br />
      <img src="docs/images/station-studio-light.png" alt="Stations Studio in Light Mist theme showing Producer Brief, presentation formats, and host voices" width="100%" />
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <strong>Admin → Insights (41 Metrics)</strong><br />
      Overview, Listening, Pipeline, Cost, and Feedback cohorts backed by daily SQLite rollups and privacy-scrubbed telemetry.<br /><br />
      <img src="docs/images/admin-insights-dark.png" alt="Admin Insights dashboard showing listening, cost, and pipeline telemetry charts" width="100%" />
    </td>
    <td width="50%" valign="top">
      <strong>Admin → AI Multi-Provider Routing</strong><br />
      Per-role provider/model routing, effort levels, rate pacing, and environment-backed API key status.<br /><br />
      <img src="docs/images/admin-ai-routing-dark.png" alt="Admin AI settings showing per-role multi-provider routing and environment variable key status" width="100%" />
    </td>
  </tr>
</table>

---

## Testing &amp; Verification

All automated suites run completely offline against closed HTTP fixtures and deterministic mocks (zero paid provider calls):

```bash
make check           # Markdown link/anchor check + go vet + TypeScript typecheck
go test ./...        # Go unit & integration suite (excludes opt-in -tags=perf)
make test            # Full Go suite with -race detector
make test-release    # Python deployment, recovery, backup & schema portability tests
make test-collector  # Local coding-agent session collector tests
make test-shards     # Verify Playwright 4-shard partitioning (1,200+ E2E tests)
make test-web        # Playwright browser E2E suite (closed local fixtures)
```

---

## Self-Hosting &amp; Operator CLI

For multi-user or public deployments, run Rill in authenticated `-access-mode invited` mode with `-production` and an exact HTTPS `-public-origin`:

```bash
go run ./cmd/rill \
  -access-mode invited \
  -public-origin https://your-domain.example \
  -production
```

Manage accounts, one-time login codes, and production kill switches locally via `cmd/rill-access`:

```bash
go run ./cmd/rill-access -data data -create-account admin -role admin
go run ./cmd/rill-access -data data -issue-code <account-id> -code-ttl 30m
go run ./cmd/rill-access -data data -stop-production
```

For reproducible static Linux/amd64 builds, zero-downtime blue/green slot promotion behind Nginx + Cloudflare Tunnel, and encrypted online SQLite/Temporal backups, see [docs/deployment.md](docs/deployment.md).

---

## Documentation

Browse the full curated index in [docs/README.md](docs/README.md):

| Guide | Topic |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | System boundaries, SQLite WAL design, and audio pipeline |
| [docs/workflows.md](docs/workflows.md) | Temporal durable workflows, effect receipts, and replay safety |
| [docs/providers.md](docs/providers.md) | Multi-provider LLM/TTS adapters, effort routing, and rate pacing |
| [docs/research/writer-model-comparison.md](docs/research/writer-model-comparison.md) | Offline frozen-input writer bake-off (`cmd/story-judge-eval`) |
| [docs/insights.md](docs/insights.md) | Formal specification of all 41 Admin Insights metrics |
| [docs/storylines.md](docs/storylines.md) | Multi-story storylines and per-listener contextual follow-ups |
| [docs/creator-api.md](docs/creator-api.md) | Machine-token Creator Pipeline API and versioned story documents |
| [docs/production-controls.md](docs/production-controls.md) | Weekly micro-USD budgets, admission gates, and Production Stop |
| [docs/deployment.md](docs/deployment.md) | Reproducible releases, blue/green promotion, and disaster recovery |

---

## Contributing, Security &amp; License

- Contributions are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) for setup instructions and PR verification gates.
- To report a security issue privately, see [SECURITY.md](SECURITY.md).
- Released under the [MIT License](LICENSE).
