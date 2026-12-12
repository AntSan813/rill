import { lazy, Suspense } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import type { StationAir, StationView } from "@/components/station-workspace";
import { useShell } from "@/shell-context";
import { Loader } from "@/components/loader";
import { ReportProblemButton } from "@/components/listener-reporter";

const StationWorkspace = lazy(() => import("@/components/station-workspace").then(module => ({ default: module.StationWorkspace })));

// The directory container carries the page gutters the fallback stands in for.
const opening = <div className="station-directory"><p className="settings-help loading-state" role="status"><Loader placement="panel" />Opening stations…</p></div>;

export function StationsPage({ view = "about" }: { view?: StationView }) {
  const shell = useShell();
  const navigate = useNavigate();
  const { stationId, section } = useParams();
  const publication = useSearchParams()[0].get("publication") || undefined;
  const known = !stationId || shell.channels.some(station => station.id === stationId);
  if (shell.sharedUnavailable || stationId && shell.ready && !known) return (
    <section className="station-detail station-unavailable">
      <h1>{shell.sharedUnavailable ? "This shared link is unavailable." : "This station is unavailable."}</h1>
      <p className="creator-note">The station may be private or no longer available to your account.</p>
      <Link className="station-unavailable-link" to="/stations">Browse stations</Link>
      <ReportProblemButton fromError />
    </section>
  );
  if (!known) return opening;
  const phase = shell.player.phase;
  const air: StationAir | undefined = shell.radio.started && !!shell.busy || phase === "preparing" ? "preparing" : phase === "playing" || phase === "paused" || phase === "waiting" ? phase : undefined;
  // A publication link opens that exact saved version among the station's stories.
  const effectiveView = view === "about" && publication ? "stories" : view;
  return (
    <Suspense fallback={opening}>
      <StationWorkspace
        onboarding={shell.onboarding}
        channels={shell.channels}
        topics={shell.topics}
        selectedId={stationId ?? null}
        view={effectiveView}
        section={section}
        currentId={shell.channel?.id}
        initialPublication={publication}
        onNavigate={path => navigate(path, { viewTransition: true })}
        onSaved={shell.stationSaved}
        onListen={shell.listenStation}
        onCatalogSaved={shell.catalogSaved}
        onPlayPublication={(segment, station) => shell.playHistory({ segment_id: segment.id, story_id: segment.story_id, station_id: station || segment.channel_id || null })}
        favorites={shell.preferences.preferences?.favorite_station_ids || []}
        onFavorite={shell.preferences.toggleFavorite}
        isPlaying={phase === "playing"}
        air={air}
        volume={shell.player.volume}
        onToggle={shell.controls.toggle}
        onPreviewStart={() => { if (shell.player.phase === "playing" || shell.player.phase === "preparing" || shell.player.phase === "waiting") shell.player.toggle(); }}
      />
    </Suspense>
  );
}
