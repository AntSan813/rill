import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useState } from "react";
import { Link, useRouteError } from "react-router";
import { Button } from "@/components/ui/button";
import { useShell } from "@/shell-context";

function isImportError(error: unknown) {
  const message = error instanceof Error ? error.message : typeof error === "string" ? error : "";
  return /failed to fetch dynamically imported module|error loading dynamically imported module|importing a module script failed|unable to preload css for/i.test(message);
}

function PageErrorMessage({ error, playing = false, fullPage = false }: { error: unknown; playing?: boolean; fullPage?: boolean }) {
  const stale = isImportError(error);
  // Deferring for playback keeps the notice open even if the listener pauses.
  const [playingOnOpen] = useState(playing);
  useEffect(() => {
    if (!stale || playingOnOpen) return;
    try {
      const now = Date.now(), previous = Number(sessionStorage.getItem("rill.page-reload"));
      if (previous && now - previous < 60_000) return;
      sessionStorage.setItem("rill.page-reload", String(now));
    } catch { return; }
    // React.lazy retains the failed import; only a new document can retry it.
    window.location.reload();
  }, [stale, playingOnOpen]);
  return (
    <section className="page-message" role="alert">
      <h1>{stale ? "Rill has been updated." : "This page failed to display."}</h1>
      <p>{stale ? "Reload to open this page." : "Reload the page or return to listening."}</p>
      <div className="page-message-actions">
        <Button onClick={() => window.location.reload()}>Reload</Button>
        <Link to="/" reloadDocument={fullPage}>Back to listening</Link>
      </div>
    <ReportProblemButton fromError /></section>
  );
}

export function PageError() {
  const error = useRouteError(), shell = useShell();
  return <PageErrorMessage error={error} playing={shell.player.phase === "playing"} />;
}

export function RootError() {
  const error = useRouteError();
  return <main className="page-error-root"><PageErrorMessage error={error} fullPage /></main>;
}
