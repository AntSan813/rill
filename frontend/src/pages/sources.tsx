import { ReportProblemButton } from "@/components/listener-reporter";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { OwnedSources } from "@/components/owned-sources";
import { SourceCard, SourceItemsDialog } from "@/components/source-card";
import { PageHeader, SectionHeading } from "@/components/page-header";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { useSourceActivity } from "@/hooks/use-source-activity";
import { activeTopics, stationsUsing, usageCopy } from "@/lib/sources";
import { api, type StationOptions } from "@/lib/api";
import { hasCapability } from "@/lib/access";
import { useShell } from "@/shell-context";
import "./sources.css";

const message = (error: unknown) => error instanceof Error ? error.message : "Please try again.";

/** The account's own sources, managed apart from any one station. */
export function SourcesPage() {
  const shell = useShell();
  const allowed = hasCapability(shell.session, "create_sources");
  const [options, setOptions] = useState<StationOptions | null>(null);
  const [error, setError] = useState("");
  const [previewID, setPreviewID] = useState<string | null>(null);
  const trigger = useRef<HTMLButtonElement | null>(null);
  const activity = useSourceActivity(allowed && !!options);
  const load = useCallback(async (signal?: AbortSignal) => {
    setError("");
    try {
      const value = await api.sourceOptions(signal);
      if (!signal?.aborted) setOptions(value);
    } catch (error) { if (!signal?.aborted) setError(message(error)); }
  }, []);
  useEffect(() => {
    if (!allowed) return;
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [allowed, load]);
  const usage = (sourceID: string) => {
    const source = options?.sources.find(source => source.id === sourceID);
    return usageCopy(source ? stationsUsing(source, shell.channels) : []);
  };
  const catalog = options?.sources.filter(source => source.scope === "catalog").sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" })) || [];
  const preview = catalog.find(source => source.id === previewID);
  return (
    <section className="settings-page sources-page">
      <PageHeader title="Sources" status="Your sources stay private; listeners hear only what you publish." />
      {!allowed ? <p className="plan-access-note">Your own sources come with the Creator and Studio plans.</p>
        : error ? <div className="sources-error" role="alert"><p>{error}</p><Button variant="outline" onClick={() => void load()}>Try again</Button><ReportProblemButton fromError /></div>
        : !options ? <p className="settings-help sources-loading loading-state" role="status"><Loader placement="panel" />Loading your sources…</p>
        : <>
          {activity.status === "unavailable" && <p className="settings-help" role="status">Source status isn't available right now.<ReportProblemButton fromError /></p>}
          {activity.status === "loading" && <p className="settings-help sources-loading loading-state" role="status"><Loader placement="panel" />Loading source status…</p>}
          {options.can_create_sources
            ? <OwnedSources options={options} activity={activity} onChanged={() => load()} usage={usage} />
            : <p className="plan-access-note">Adding your own sources isn't available on this server.</p>}
          <section className="station-catalog sources-catalog" aria-label="Shared catalog">
            <SectionHeading title="Shared catalog" description={<>Choose sources in a station's Studio, under Sources.{shell.canAdmin && <> <Link to="/admin/sources">Manage the catalog</Link></>}</>} />
            {catalog.length ? <ul className="station-grid" role="list">{catalog.map(source => <li key={source.id}><SourceCard source={source} activity={activity.status === "ready" ? activity.byId.get(source.id) : undefined} topics={activeTopics(source, options)} usage={usage(source.id)} actions={<Button variant="outline" size="sm" aria-label={`Preview ${source.name}`} onClick={event => { trigger.current = event.currentTarget; setPreviewID(source.id); }}>Preview</Button>} /></li>)}</ul> : <div className="page-empty">No shared sources yet.</div>}
          </section>
          <Dialog open={!!preview} onOpenChange={open => { if (!open) setPreviewID(null); }}><DialogContent className="studio-dialog pipeline-dialog" onCloseAutoFocus={event => { event.preventDefault(); trigger.current?.focus(); }}>{preview && <SourceItemsDialog source={preview} activity={activity.byId.get(preview.id)} />}</DialogContent></Dialog>
        </>}
    </section>
  );
}
