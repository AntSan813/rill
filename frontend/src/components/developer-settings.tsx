import { useEffect, useRef, useState } from "react";
import { ReportProblemButton } from "@/components/listener-reporter";
import { ApiError } from "@/lib/http";
import { developerSettingsAPI, type DeveloperSettings as Settings } from "@/lib/developer-settings-api";
import { PageHeader, PageSection } from "@/components/page-header";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import "@/components/developer-settings.css";

const message = (error: unknown) => error instanceof Error ? error.message : "Developer settings could not be saved.";

export function DeveloperSettings({ onSaved }: { onSaved?: () => void } = {}) {
  const [saved, setSaved] = useState<Settings | null>(null), [draft, setDraft] = useState<Settings | null>(null);
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [conflict, setConflict] = useState(false), [success, setSuccess] = useState(false);
  const pending = useRef<AbortController | null>(null);
  const load = async () => {
    pending.current?.abort(); const controller = new AbortController(); pending.current = controller;
    setBusy(true); setError("");
    try {
      const value = await developerSettingsAPI.get(controller.signal);
      if (!controller.signal.aborted) { setSaved(value); setDraft(value); setConflict(false); setSuccess(false); }
    } catch (error) { if (!controller.signal.aborted) setError(message(error)); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  useEffect(() => { void load(); return () => pending.current?.abort(); }, []);
  const dirty = !!draft && !!saved && ["prepare_stories", "preparation_depth", "story_length", "show_story_details", "segment_ratings", "catalog_refresh_seconds"].some(key => draft[key as keyof Settings] !== saved[key as keyof Settings]);
  const valid = !!draft && Number.isInteger(draft.catalog_refresh_seconds) && draft.catalog_refresh_seconds >= 30 && draft.catalog_refresh_seconds <= 600;
  const change = (value: Partial<Settings>) => { setDraft(current => current && { ...current, ...value }); setSuccess(false); };
  const save = async () => {
    if (!draft || !dirty || !valid || busy || conflict) return;
    const controller = new AbortController(); pending.current = controller; setBusy(true); setError(""); setSuccess(false);
    try {
      const value = await developerSettingsAPI.save(draft, controller.signal);
      if (!controller.signal.aborted) { setSaved(value); setDraft(value); setSuccess(true); onSaved?.(); }
    } catch (error) { if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  return <section className="system-settings-page developer-settings-page">
    <PageHeader title="Developer" status="Switches for this stage of development. They apply to new work." />
    {!draft ? <div role={error ? "alert" : "status"} className="settings-help">{busy ? <><Loader />Loading settings</> : <><p>{error}</p><Button variant="outline" onClick={() => void load()}>Try again</Button><ReportProblemButton fromError /></>}</div> :
      <form onSubmit={event => { event.preventDefault(); void save(); }}>
        <div className="page-sections">
          <PageSection title="Preparation">
            <div className="developer-setting-row">
              <div><label id="prepare-stories-label" htmlFor="prepare-stories">Prepare stories</label><p id="prepare-stories-help">Prepare on play, or keep the top story ready for recently played stations.</p></div>
              <Select value={draft.prepare_stories} disabled={busy} onValueChange={value => change({ prepare_stories: value as Settings["prepare_stories"] })}>
                <SelectTrigger id="prepare-stories" aria-labelledby="prepare-stories-label" aria-describedby="prepare-stories-help"><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="on_play">When I press play</SelectItem><SelectItem value="ahead_of_time">Ahead of time</SelectItem></SelectContent>
              </Select>
            </div>
            <div className="developer-setting-row">
              <div><label id="preparation-depth-label" htmlFor="preparation-depth">Prepare while a story plays</label><p id="preparation-depth-help">How many next stories to prepare during listening.</p></div>
              <Select value={String(draft.preparation_depth)} disabled={busy} onValueChange={value => change({ preparation_depth: Number(value) as Settings["preparation_depth"] })}>
                <SelectTrigger id="preparation-depth" aria-labelledby="preparation-depth-label" aria-describedby="preparation-depth-help"><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="0">0 next stories</SelectItem><SelectItem value="1">1 next story</SelectItem><SelectItem value="2">2 next stories</SelectItem></SelectContent>
              </Select>
            </div>
            <div className="developer-setting-row">
              <div><label id="story-length-label" htmlFor="story-length">Story length</label><p id="story-length-help">Keep stories short, or follow the station’s length settings.</p></div>
              <Select value={draft.story_length} disabled={busy} onValueChange={value => change({ story_length: value as Settings["story_length"] })}>
                <SelectTrigger id="story-length" aria-labelledby="story-length-label" aria-describedby="story-length-help"><SelectValue /></SelectTrigger>
                <SelectContent><SelectItem value="short">Short only</SelectItem><SelectItem value="normal">Normal</SelectItem></SelectContent>
              </Select>
            </div>
          </PageSection>
          <PageSection title="News sources">
            <div className="developer-setting-row">
              <div><label htmlFor="catalog-refresh-seconds">Catalog refresh time limit (seconds)</label><p id="catalog-refresh-help">Allow 30–600 seconds for all sources. Each feed has its own 20-second limit.</p></div>
              <Input id="catalog-refresh-seconds" type="number" min={30} max={600} step={1} value={draft.catalog_refresh_seconds || ""} disabled={busy} aria-describedby="catalog-refresh-help" onChange={event => change({ catalog_refresh_seconds: Number(event.target.value) })} />
            </div>
          </PageSection>
          <PageSection title="Player">
            {typeof draft.segment_ratings === "boolean" && <div className="developer-setting-row">
              <div><label htmlFor="segment-ratings">Segment ratings</label><p id="segment-ratings-help">Let listeners mark stories useful or not useful and add optional feedback.</p></div>
              <Switch id="segment-ratings" checked={draft.segment_ratings} disabled={busy} onCheckedChange={value => change({ segment_ratings: value })} aria-describedby="segment-ratings-help" />
            </div>}
            <div className="developer-setting-row">
              <div><label htmlFor="show-story-details">Show story details in the player</label><p id="show-story-details-help">Let administrators inspect how a story was prepared and what it cost.</p></div>
              <Switch id="show-story-details" checked={draft.show_story_details} disabled={busy} onCheckedChange={value => change({ show_story_details: value })} aria-describedby="show-story-details-help" />
            </div>
          </PageSection>
        </div>
        <div className="developer-setting-actions">
          <p role={error ? "alert" : "status"} className={error ? "settings-error" : "settings-help"}>{error || (busy ? "Saving…" : dirty ? "Unsaved changes" : success ? "Settings saved." : "")}{error && <ReportProblemButton fromError />}</p>
          <div>{conflict && <Button type="button" variant="outline" disabled={busy} onClick={() => void load()}>Reload settings</Button>}
            <Button type="button" variant="ghost" disabled={!dirty || busy} onClick={() => { setDraft(saved); setError(""); setSuccess(false); }}>Cancel</Button>
            <Button disabled={!dirty || !valid || busy || conflict}>{busy && <Loader />}Save changes</Button></div>
        </div>
      </form>}
  </section>;
}
