<p align="center">
  <img src="docs/images/logo.svg" alt="Rill — Your world, in conversation." width="920" />
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-f7c04a?style=flat-square" alt="License: MIT" /></a>
  <img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+" />
  <img src="https://img.shields.io/badge/React%2019-TypeScript-61DAFB?style=flat-square&logo=react&logoColor=1b1422" alt="React 19 + TypeScript" />
  <img src="https://img.shields.io/badge/Self--Hosted-SQLite-8fe0b0?style=flat-square" alt="Self-Hosted SQLite" />
</p>

<p align="center">
  <strong>Your world, in conversation.</strong><br />
  A self-hosted AI audio newsroom that turns your RSS feeds, websites, and Bluesky follows into grounded, two-host audio briefings you can listen to like radio.
</p>

<p align="center">
  <a href="#quickstart">Quickstart</a> ·
  <a href="#how-it-works">How It Works</a> ·
  <a href="#stations--transcripts">Stations &amp; Transcripts</a> ·
  <a href="#providers--weekly-budgets">Providers &amp; Budgets</a> ·
  <a href="#testing-models--prompts-offline">Offline Evals</a> ·
  <a href="docs/README.md">Docs</a>
</p>

<p align="center">
  <img src="docs/images/listen-stage-dark.png" alt="Rill Listen stage showing the radial player, active story headline, live host caption, and Up next queue" width="100%" />
</p>

---

## Why Rill?

Most AI audio tools summarize a link in one prompt and hope nothing gets invented. Rill is built to feel like a calm, trustworthy daily broadcast you control:

- **Grounded in sources:** Every episode cites the underlying articles from your RSS feeds, websites, or Bluesky accounts. Before audio is generated, a separate reviewer model checks the script against the original reporting and can request a revision.
- **Built for finite listening:** Stations organize stories into a clear queue (*Arrivals → Fresh → Unheard*) instead of an endless feed, with synced transcripts and clickable citations for every turn.
- **Bring your own models — or none at all:** Start immediately with zero API keys in preview mode. When you're ready, plug in Anthropic, OpenAI, Gemini, or OpenRouter, assign different models per role, and cap weekly spend.
- **Single binary, your hardware:** Ships as one Go + React binary backed by local SQLite, with optional [Temporal](https://temporal.io/) workflows if you want durable retries across rate limits and restarts.

---

## Quickstart

Rill works out of the box with **zero API keys**: it starts in preview mode with excerpted stories, browser speech playback, local SQLite storage, and three default public RSS feeds.

### Docker Compose (Recommended)

```bash
git clone https://github.com/AntSan813/rill.git
cd rill
docker compose up
```

Open **[http://127.0.0.1:8768](http://127.0.0.1:8768)** and press **Play** on *The AI Signal*.

To run with a local Temporal dev server (Temporal UI on `:8233`):

```bash
FINALFM_TEMPORAL_ENABLED=true \
FINALFM_TEMPORAL_ADDRESS=temporal:7233 \
FINALFM_TEMPORAL_NAMESPACE=default \
FINALFM_TEMPORAL_TLS=false \
docker compose --profile temporal up
```

### Build from Source

Requires Go `1.26+`, Node.js `22.12+`, `gcc`, `pkg-config`, and `libopus` (`sudo apt-get install build-essential pkg-config libopus-dev` on Debian/Ubuntu, or `brew install pkg-config opus` on macOS).

```bash
cp .env.example .env
npm ci && npm run build
go run ./cmd/rill
```

Want an instant offline preview with zero network calls? Seed the bundled sample snapshot:

```bash
go run ./cmd/rill -refresh-interval 0 -seed fixtures/source-snapshot.json
```

### Enabling AI Writers & Voices

1. Add one or more provider keys to `.env` (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, or `FINALFM_PROVIDER_KEY_OPENROUTER`).
2. Validate your configuration offline without calling any provider:
   ```bash
   go run ./cmd/rill -check-config
   ```
3. Restart Rill and open **Admin → AI** to assign providers, models, and weekly spending limits.

---

## How It Works

<p align="center">
  <img src="docs/images/architecture.svg" alt="How Rill works: Sources, Curation, Script and Fact-Check, Voice Synthesis, and Listen Stage over SQLite, multi-provider AI, and optional Temporal workflows" width="100%" />
</p>

Rill collects articles from your configured feeds, clusters related coverage into storylines, and ranks what fits each station's Producer Brief. Selected stories go through a writer model and an independent fact-checking pass before host voices are synthesized and cached for playback.

For the full system design, security boundaries, and Temporal workflow details, see [docs/architecture.md](docs/architecture.md) and [docs/workflows.md](docs/workflows.md).

---

## Stations & Transcripts

Create as many stations as you want — each with its own sources, editorial **Producer Brief**, presentation format (*Conversation*, *Explainer*, *Quick take*, or *Host critique*), and host voices.

<p align="center">
  <img src="docs/images/station-studio-light.png" alt="Rill Station Studio in light theme showing Producer Brief, presentation formats, and host voice settings" width="100%" />
</p>

While listening, open the **Transcript & Sources** drawer to follow host dialogue in sync with playback and jump straight to any cited article.

<p align="center">
  <img src="docs/images/transcript-sources-dark.png" alt="Rill Transcript and Sources drawer showing alternating host turns and clickable cited articles" width="100%" />
</p>

---

## Providers & Weekly Budgets

Mix and match providers across writing, fact-checking, story ranking, and host voices — with per-station and shared weekly spending caps plus a one-click **Production Stop** switch.

| Provider | Text &amp; Editorial Roles | Host Voices (TTS) | Environment Variable |
| --- | :---: | :---: | --- |
| **Anthropic** | Yes | — | `ANTHROPIC_API_KEY` |
| **OpenAI** | Yes | Yes | `OPENAI_API_KEY` |
| **Gemini** | Yes | Yes | `GEMINI_API_KEY` |
| **OpenRouter / Compatible** | Yes | — | `FINALFM_PROVIDER_KEY_OPENROUTER` |
| **Zero-Key Preview** | Excerpts | Browser speech | *(none required)* |

<p align="center">
  <img src="docs/images/admin-ai-routing-dark.png" alt="Admin AI settings showing per-role multi-provider routing and API key status" width="100%" />
</p>

---

## Testing Models &amp; Prompts Offline

Before switching models or editing prompts on a live station, you can replay frozen station snapshots through the exact production writer-and-checker pipeline with a hard dollar budget (`cmd/story-judge-eval`):

```bash
# Offline dry run (zero API keys, zero network calls)
go run ./cmd/story-judge-eval \
  -mode writer \
  -inputs cmd/story-judge-eval/testdata/writer-inputs.json \
  -out /tmp/rill-eval-dry-run \
  -dry-run
```

See [docs/research/writer-model-comparison.md](docs/research/writer-model-comparison.md) for live multi-model bake-off usage, dataset pinning, and model comparison notes.

---

## Self-Hosting &amp; Development

### Invited Multi-User Mode

For public or shared deployments behind HTTPS, enable invited accounts and manage users locally with `cmd/rill-access`:

```bash
go run ./cmd/rill -access-mode invited -public-origin https://your-domain.example -production

# Create an admin account and issue a one-time login code
go run ./cmd/rill-access -data data -create-account admin -role admin
go run ./cmd/rill-access -data data -issue-code <account-id> -code-ttl 30m
```

See [docs/deployment.md](docs/deployment.md) for static Linux release builds, Nginx + Cloudflare Tunnel setup, and encrypted backups.

### Running Tests Locally

All test suites run completely offline with zero paid API calls:

```bash
make check          # Docs links, go vet, and TypeScript typecheck
go test ./...       # Go unit and integration tests
make test-web       # Playwright browser tests against local fixtures
```

---

## Documentation

Browse the full index in [docs/README.md](docs/README.md):

| Guide | What it covers |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | System boundaries, SQLite storage, and audio pipeline |
| [docs/workflows.md](docs/workflows.md) | Optional Temporal durable workflows and crash recovery |
| [docs/providers.md](docs/providers.md) | Multi-provider LLM &amp; TTS routing, effort levels, and pacing |
| [docs/production-controls.md](docs/production-controls.md) | Weekly spending caps and Production Stop |
| [docs/storylines.md](docs/storylines.md) | Storyline clustering and follow-up coverage |
| [docs/creator-api.md](docs/creator-api.md) | Creator Pipeline API for external editorial workflows |
| [docs/insights.md](docs/insights.md) | Admin Insights dashboard and listening telemetry |
| [docs/research/writer-model-comparison.md](docs/research/writer-model-comparison.md) | Offline model bake-offs and prompt evaluation methodology |
| [docs/deployment.md](docs/deployment.md) | Production deployment, upgrades, and backups |

---

## Contributing, Security &amp; License

- Contributions are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md).
- To report a security vulnerability privately, see [SECURITY.md](SECURITY.md).
- Licensed under the [MIT License](LICENSE).
