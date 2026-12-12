# Rill frontend

React/TypeScript/shadcn interface using the selected **Sleeve** direction. It uses aubergine/mist themes, self-hosted Bricolage Grotesque and Figtree (`src/fonts`), Phosphor icons and Radix primitives, with subtle motion and reduced-motion support.

## Develop and build

From the project root:

```sh
npm ci
npm run dev
```

Keep Go running at `127.0.0.1:8768`. Vite serves `http://127.0.0.1:5179` and proxies `/v1` and `/health`. Set `FINALFM_DEV_API` to override that development proxy target. `npm run build` creates `frontend/dist` for Go's same-origin server. Optional `VITE_API_URL` is a build-time override; a separate origin must be allowed by the backend. [Server setup](../README.md).

## Component ownership

| Area | Responsibility |
| --- | --- |
| `App.tsx` | Views, account boundary, active station, listener selection and shared dialogs. |
| `hooks/use-player.ts` | Persistent native/device playback, finite boundaries, bounded successor/segue preparation and cancellation. |
| `hooks/use-station-listening.ts` | Read-only listener selection, exact publication preparation, arrival baseline and active-run state. |
| `hooks/use-completion-outbox.ts`, `lib/completion-storage.ts` | Durable per-account completion occurrences, exact receipt checks and independent cross-tab records. |
| `hooks/use-station-feed.ts` | Read-only polling every 15 seconds while visible, without overlap. |
| `hooks/use-listening-tracker.ts` | Actual audible story time, cumulative heartbeats and completion-independent sessions. |
| `hooks/use-listener-preferences.ts` | Shared versioned preference state and serialized saves. |
| `lib/http.ts`, `models.ts`, `api.ts`, `listener-api.ts` | Shared transport/identity, wire types and station/listener clients. Existing `api.ts` imports remain compatible. |
| `components` | Studio, owned station editors, personal Settings and lazy-loaded Admin views. |
| `components/ui`, `lib/utils.ts` | Shadcn/Radix primitives and the common class utility configured in `components.json`. |
| `index.css`, `studio.css`, `components/user-settings.css` | Theme tokens, fixed shell, internal scrolling and component styles. |

## Behavior contracts

The player stays mounted across views. Stories shows muted completed occurrences before current/queued stories; incoming reporting joins at boundaries. A healthy exhausted station waits and can resume the same active run when a new story becomes available. Completed coverage is excluded independently for each station. Audio cue/Host segue choices persist per listener. Pause, Stop, account replacement and late callbacks cannot restart a canceled player. Standalone stories stop after their own conversation. [Queue and transitions](../docs/curation/queue.md) · [Shared recordings](../docs/curation/playback.md).

Metadata reads and saves make no generation request. Playback/auditions can prepare shared audio. Failed provider requests remain visible and never silently switch to device speech. Preview mode reads actual transcript text, with approximate timing and disabled seeking; generated and source-excerpt scripts remain visibly distinct.

Stations separates Public/My stations/Community, creator drafts/publication, owner audience totals and reusable source/topic configuration. Invited mode uses server-authenticated sessions and roles; trusted-local identities remain a separate development mode. Settings contains measured listening/history/favorites and saved speed, volume and transitions; model costs belong under Admin. [Stations and listening](../docs/curation/stations.md) · [Admin](../docs/curation/admin.md) · [API](../docs/api.md).

The shell occupies the viewport without a document scrollbar; content regions/dialogs scroll internally. Light/dark/system appearance persists locally, including startup theme application and OS changes.

## Checks

```sh
npm run typecheck
npm run build
npm run test:e2e
```

Browser fixtures use fictional news, synthetic WAV silence and controlled device-speech callbacks with no paid calls. Install Chromium with `npm exec --workspace frontend -- playwright install chromium`, or set `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH`. They verify media lifecycle and UI behavior, rather than voice personality.

Playwright starts its own Vite server with `FINALFM_DEV_API` set to loopback port 1, which refuses connections, and clears `VITE_API_URL` to keep browser API requests on that origin. Requests that escape fixture mocks receive a proxy error instead of reaching the development backend. It never reuses an existing development server; set `E2E_PORT` when that port is already occupied.
