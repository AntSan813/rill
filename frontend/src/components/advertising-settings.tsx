import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { Check } from "@phosphor-icons/react";
import { RadioGroup as RadioGroupPrimitive } from "radix-ui";
import { Loader } from "@/components/loader";
import { PageHeader, PageSection } from "@/components/page-header";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { SponsorSpots } from "@/components/sponsor-spots-settings";
import { ApiError } from "@/lib/http";
import { advertisingAPI, type AdBasis, type AdvertisingResponse, type AdvertisingSettings as SavedAdvertising, type GoogleAdConfig, emptyGoogleAds } from "@/lib/advertising-api";

const message = (error: unknown) => error instanceof Error ? error.message : "Advertising settings could not be saved.";
const displayInterval = (basis: AdBasis, value: number | null) => value === null ? "" : String(basis === "audible_time" ? value / 60_000 : value);

type Draft = { basis: AdBasis; enabled: boolean; free: string; creator: string; google: GoogleAdConfig };
const draftOf = (saved: SavedAdvertising): Draft => ({
  basis: saved.basis, enabled: saved.enabled, google: saved.google || emptyGoogleAds,
  free: displayInterval(saved.basis, saved.tiers.free.interval), creator: displayInterval(saved.basis, saved.tiers.creator.interval),
});

type Status = { on: boolean; detail: string };
/** Whether audio breaks and the display banner can serve now, from saved values only. */
export function advertisingStatus(saved: SavedAdvertising, activeSpots: number | null = null): { audio: Status; display: Status } {
  const google = saved.google || emptyGoogleAds;
  const free = saved.tiers.free.interval, creator = saved.tiers.creator.interval;
  const valid = free !== null && creator !== null && Number.isSafeInteger(free) && Number.isSafeInteger(creator) && free > 0 && creator > free;
  const audio: Status = saved.basis === "unconfigured" ? { on: false, detail: "Set a break schedule, then turn on Audio breaks." }
    : !saved.enabled ? { on: false, detail: "Turned off. Turn on Audio breaks to start them." }
    : !valid ? { on: false, detail: "Set positive Free and Creator intervals, with Creator longer than Free." }
    : { on: true, detail: activeSpots === null ? "Checking active sponsor spots." : activeSpots > 0 ? `${activeSpots} active sponsor spot${activeSpots === 1 ? "" : "s"}. Studio never hears ads.` : "On, but no sponsor spot is active, so breaks are skipped" };
  const missing = [!google.display_client && "a publisher ID", !google.display_slot && "a display slot ID"].filter(Boolean).join(" and ");
  const display: Status = google.display_enabled ? { on: true, detail: "Shows to Free and Creator listeners while a station plays." }
    : missing ? { on: false, detail: `Add ${missing} to turn it on.` }
    : { on: false, detail: "Turned off. Turn on Display banner to show it." };
  return { audio, display };
}

function Toggle({ label, detail, checked, disabled, onChange }: { label: string; detail: string; checked: boolean; disabled: boolean; onChange: (value: boolean) => void }) {
  return <label className="ad-switch" data-disabled={disabled || undefined}>
    <span><strong>{label}</strong><small>{detail}</small></span>
    <Switch aria-label={label} checked={checked} disabled={disabled} onCheckedChange={onChange} />
  </label>;
}

export function AdvertisingSettings({ readOnly = false }: { readOnly?: boolean }) {
  const [value, setValue] = useState<AdvertisingResponse | null>(null), [draft, setDraft] = useState<Draft | null>(null);
  const [loading, setLoading] = useState(true), [saving, setSaving] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState(""), [conflict, setConflict] = useState(false), [retry, setRetry] = useState(0);
  const [activeSpots, setActiveSpots] = useState<number | null>(null);
  const mutation = useRef<AbortController | null>(null);
  useEffect(() => () => mutation.current?.abort(), []);
  const accept = (next: AdvertisingResponse) => { setValue(next); setDraft(draftOf(next.settings)); setConflict(false); };
  useEffect(() => {
    const controller = new AbortController(); setLoading(true);
    void advertisingAPI.read(controller.signal).then(next => { if (!controller.signal.aborted) { accept(next); setError(""); } })
      .catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [retry]);
  const change = (patch: (old: Draft) => Partial<Draft>) => { setDraft(old => old && { ...old, ...patch(old) }); setError(""); setNotice(""); };
  const google = (patch: (old: GoogleAdConfig) => Partial<GoogleAdConfig>) => change(old => ({ google: { ...old.google, ...patch(old.google) } }));

  const basis = draft?.basis || "unconfigured";
  const scale = basis === "audible_time" ? 60_000 : 1, freeInterval = Number(draft?.free) * scale, creatorInterval = Number(draft?.creator) * scale;
  const entered = !!draft && draft.free.trim() !== "" && draft.creator.trim() !== "";
  const positive = entered && Number.isSafeInteger(freeInterval) && Number.isSafeInteger(creatorInterval) && freeInterval > 0 && creatorInterval > 0;
  const configured = positive && creatorInterval > freeInterval;
  const valid = basis === "unconfigured" ? !draft?.enabled : configured;
  const scheduleProblem = basis === "unconfigured" ? "" : !entered ? "Set how often breaks happen for Free and Creator." : !positive ? "Use a number above zero for Free and Creator." : !configured ? "Creator must be longer than Free." : "";
  const dirty = !!value && !!draft && JSON.stringify(draft) !== JSON.stringify(draftOf(value.settings));
  const busy = loading || saving || readOnly;
  const save = async () => {
    if (!value || !draft || !valid || saving || conflict || readOnly) return;
    const controller = new AbortController(); mutation.current = controller; setSaving(true); setError(""); setNotice("");
    const g = draft.google;
    try {
      const next = await advertisingAPI.save({ revision: value.settings.revision, enabled: draft.enabled, basis, tiers: { free: { ad_free: false, interval: basis === "unconfigured" ? null : freeInterval }, creator: { ad_free: false, interval: basis === "unconfigured" ? null : creatorInterval }, studio: { ad_free: true, interval: null } }, house_creative_id: null, google: g.audio_tag_url || g.display_client || g.display_slot || g.audio_enabled || g.display_enabled ? g : undefined }, controller.signal);
      if (!controller.signal.aborted) { accept(next); setNotice("Advertising settings saved. Changes apply at a later story boundary."); }
    } catch (error) { if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ApiError && error.status === 409); } }
    finally { if (!controller.signal.aborted) setSaving(false); }
  };
  const status = value && advertisingStatus(value.settings, activeSpots);
  const displayNeeds = draft ? [!draft.google.display_client && "an AdSense publisher ID", !draft.google.display_slot && "a display slot ID"].filter(Boolean).join(" and ") : "";

  return <section className="admin-advertising" aria-label="Advertising settings">
    <PageHeader title="Advertising" actions={value && !readOnly && <>
      {dirty && <span className="admin-unsaved" role="status"><span aria-hidden="true" />Unsaved changes</span>}
      {dirty && <Button variant="ghost" disabled={saving} onClick={() => { accept(value); setError(""); setNotice(""); }}>Discard</Button>}
      <Button disabled={!dirty || !valid || busy || conflict} onClick={() => void save()}>{saving && <Loader />}Save changes</Button>
    </>} />
    {readOnly && <p className="admin-disabled-note" role="note">Advertising settings are read-only.</p>}
    {loading && !value && <p className="admin-loading" role="status"><Loader /> Loading advertising settings</p>}
    {notice && <p className="voice-saved admin-notice" role="status"><Check />{notice}</p>}
    {error && <div className="admin-error" role="alert"><p>{error}{conflict && " Your choices are retained. Reload to replace them with current settings."}</p>
      {(conflict || !value) && <Button variant="outline" size="sm" disabled={loading} onClick={() => { setNotice(""); setRetry(value => value + 1); }}>{conflict ? "Reload advertising settings" : "Retry advertising settings"}</Button>}<ReportProblemButton fromError /></div>}
    {value && draft && status && <form className="page-sections admin-advertising-form" onSubmit={event => { event.preventDefault(); void save(); }}>
      <fieldset className="admin-disabled-fieldset" disabled={readOnly}>
        <section className="ad-status" aria-label="Advertising status">
          <dl>{([["Audio breaks", status.audio], ["Display banner", status.display]] as const).map(([label, item]) => <div key={label} data-state={item.on ? "on" : "off"}>
            <dt><span className="ad-status-state"><span aria-hidden="true" />{item.on ? "On" : "Off"}</span><strong>{label}</strong></dt><dd>{item.detail}</dd>
          </div>)}</dl>
          <p>Google approval and fill are confirmed in Google, not here.</p>
        </section>

        <PageSection title="Google placements" description="Identifiers from your Google accounts.">
          <div className="admin-field">
            <label htmlFor="google-audio-tag">Audio ad tag</label>
            <Input id="google-audio-tag" aria-describedby="google-audio-tag-hint" value={draft.google.audio_tag_url} disabled={busy} placeholder="https://pubads.g.doubleclick.net/gampad/ads?…"
              onChange={event => { const tag = event.target.value.trim(); google(old => ({ audio_tag_url: tag, audio_enabled: !!tag && old.audio_enabled })); }} />
            <p className="admin-field-hint" id="google-audio-tag-hint">The Ad Manager VAST tag for audio. Rill adds no listener data.</p>
          </div>
          <div className="admin-field-pair">
            <div className="admin-field"><label htmlFor="google-display-client">AdSense publisher ID</label>
              <Input id="google-display-client" value={draft.google.display_client} disabled={busy} placeholder="ca-pub-…" onChange={event => { const id = event.target.value.trim(); google(old => ({ display_client: id, display_enabled: !!id && old.display_enabled })); }} /></div>
            <div className="admin-field"><label htmlFor="google-display-slot">Display slot ID</label>
              <Input id="google-display-slot" inputMode="numeric" value={draft.google.display_slot} disabled={busy} onChange={event => { const id = event.target.value.trim(); google(old => ({ display_slot: id, display_enabled: !!id && old.display_enabled })); }} /></div>
          </div>
        </PageSection>

        <PageSection title="Break schedule" description="Breaks only happen between stories.">
          <div className="admin-field"><span className="admin-field-label" id="ad-count-by">Count by</span>
            <RadioGroupPrimitive.Root className="admin-segmented" aria-labelledby="ad-count-by" value={basis === "unconfigured" ? "" : basis} disabled={busy}
              onValueChange={next => change(() => ({ basis: next as AdBasis, free: "", creator: "" }))}>
              <RadioGroupPrimitive.Item value="audible_time">Listening time</RadioGroupPrimitive.Item>
              <RadioGroupPrimitive.Item value="completed_segments">Stories heard</RadioGroupPrimitive.Item>
            </RadioGroupPrimitive.Root>
          </div>
          <div className="ad-tiers">
            {([["Free", "free"], ["Creator", "creator"]] as const).map(([label, key]) => <div className="admin-field" key={key}>
              <label htmlFor={`ad-${key}`}>{label}</label>
              <div className="admin-unit-input">
                <Input id={`ad-${key}`} aria-label={`${label} ad interval`} aria-describedby={scheduleProblem ? "ad-schedule-problem" : undefined} aria-invalid={!!scheduleProblem || undefined} type="number" min={basis === "audible_time" ? .001 : 1} step={basis === "audible_time" ? "any" : 1}
                  disabled={basis === "unconfigured" || busy} value={draft[key]} onChange={event => { const next = event.target.value; change(() => key === "free" ? { free: next } : { creator: next }); }} />
                {basis !== "unconfigured" && <span aria-hidden="true">{basis === "audible_time" ? "min" : "stories"}</span>}
              </div>
            </div>)}
            <div className="admin-field"><span className="admin-field-label">Studio</span><p className="ad-studio">No ads</p></div>
          </div>
          {basis === "unconfigured" && <p className="admin-field-hint">Choose how breaks are counted to set Free and Creator.</p>}
          {scheduleProblem && <p className="admin-field-problem" id="ad-schedule-problem">{scheduleProblem}</p>}
        </PageSection>

        <PageSection title="In each break">
          <p className="admin-field-hint">Breaks play a sponsor spot. With Google audio on, Google is tried first while the screen is on.</p>
          <Toggle label="Google audio" checked={draft.google.audio_enabled} disabled={!draft.google.audio_tag_url || busy}
            onChange={audio_enabled => google(() => ({ audio_enabled }))} detail={draft.google.audio_tag_url ? "Try Google before a sponsor spot while the screen is on." : "Needs an audio ad tag."} />
        </PageSection>

        <PageSection title="Turn on">
          <div className="ad-switches">
            <Toggle label="Audio breaks" checked={draft.enabled} disabled={basis === "unconfigured" || busy} onChange={enabled => change(() => ({ enabled }))}
              detail={basis === "unconfigured" ? "Needs a break schedule" : "For Free and Creator listeners"} />
            <Toggle label="Display banner while a station plays" checked={draft.google.display_enabled} disabled={!!displayNeeds || busy} onChange={display_enabled => google(() => ({ display_enabled }))}
              detail={displayNeeds ? `Needs ${displayNeeds}` : "For Free and Creator listeners"} />
          </div>
        </PageSection>
      </fieldset>
    </form>}
    {value && <SponsorSpots readOnly={readOnly} onActiveCount={setActiveSpots} />}
  </section>;
}
