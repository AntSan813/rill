import { createContext, useContext, useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { ThumbsDown, ThumbsUp } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { ReportProblemButton, useReporter } from "@/components/listener-reporter";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { authSnapshot, subscribeAuth } from "@/lib/session";
import { ApiError, listenerID } from "@/lib/http";
import { segmentRatingsApi, type RatingValue, type SegmentRatingInput, type SegmentRatingRecord } from "@/lib/segment-ratings-api";
import { finiteAPI } from "@/lib/finite-api";
import "./segment-rating.css";

type Entry = { value?: SegmentRatingRecord; pending: boolean; error?: string; retry?: SegmentRatingInput };
type Ratings = { enabled: boolean; entries: Record<string, Entry>; save: (id: string, value: SegmentRatingInput) => Promise<boolean> };
const Context = createContext<Ratings>({ enabled: false, entries: {}, save: async () => false });
// Matches the server RatingNoteMax; bounds listener-authored optional details.
const RatingNoteMax = 500;
// Retain a small browser-known vote history; no notes or playback context are cached.
const RatingCacheMax = 100;
function ratingCacheKey() {
  const session = authSnapshot().session;
  return `finalfm.segment-ratings.v1:${session?.mode === "invited" && session.authenticated ? session.principal.account_id : "local"}:${listenerID()}`;
}
function readRatingCache(key: string): Record<string, Entry> {
  try {
    const values: unknown = JSON.parse(localStorage.getItem(key) ?? "[]");
    if (!Array.isArray(values)) return {};
    return Object.fromEntries(values.slice(-RatingCacheMax).filter((value): value is SegmentRatingRecord => !!value && typeof value === "object" && typeof value.publication_id === "string" && ["up", "down", "none"].includes(value.rating)).map(value => [value.publication_id, { value, pending: false }]));
  } catch { return {}; }
}
function writeRatingCache(key: string, entries: Record<string, Entry>) {
  const values = Object.values(entries).flatMap(entry => entry.value ? [{ ...entry.value, note: undefined, play_id: undefined, position_ms: undefined, report_created: false }] : []).sort((a, b) => (a.updated_at ?? "").localeCompare(b.updated_at ?? "")).slice(-RatingCacheMax);
  try { localStorage.setItem(key, JSON.stringify(values)); } catch { /* Ratings still work in memory when browser storage is unavailable. */ }
}
const reasons: Record<"up" | "down", [string, string][]> = {
  up: [["clear_explanation", "Clear explanation"], ["relevant_story", "Relevant story"], ["good_depth", "Good depth"], ["good_length", "Good length"], ["natural_voices", "Natural voices"]],
  down: [["fact_wrong", "Fact seems wrong"], ["missing_context", "Missing context"], ["repetitive_stale", "Repetitive or stale"], ["not_relevant", "Not relevant to me"], ["too_long", "Too long"], ["too_shallow", "Too shallow"], ["hard_to_follow", "Hard to follow"], ["voice_pronunciation", "Voice or pronunciation"], ["audio_problem", "Audio problem"]],
};

export function SegmentRatingsProvider({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const { generation } = useSyncExternalStore(subscribeAuth, authSnapshot);
  // Keyed child discards votes and unfinished forms synchronously on account change.
  return <RatingsScope key={generation} enabled={enabled}>{children}</RatingsScope>;
}
function RatingsScope({ enabled, children }: { enabled: boolean; children: ReactNode }) {
  const [cacheKey] = useState(ratingCacheKey);
  const [entries, setEntries] = useState<Record<string, Entry>>(() => readRatingCache(cacheKey));
  const busy = useRef(new Set<string>());
  const active = useRef(true);
  useEffect(() => { active.current = true; return () => { active.current = false; }; }, []);
  const save = async (id: string, input: SegmentRatingInput) => {
    if (!enabled || busy.current.has(id)) return false;
    busy.current.add(id);
    setEntries(values => ({ ...values, [id]: { ...values[id], pending: true } }));
    try {
      const value = await segmentRatingsApi.save(id, input);
      if (active.current) setEntries(values => { const next = { ...values, [id]: { value, pending: false } }; writeRatingCache(cacheKey, next); return next; });
      return active.current;
    } catch (error) {
      if (active.current && !(error instanceof DOMException && error.name === "AbortError")) setEntries(values => ({ ...values, [id]: { ...values[id], pending: false, retry: input, error: error instanceof ApiError && (error.status === 404 || error.code === "feature_disabled") ? "Ratings are unavailable on this server. Your vote was not saved." : error instanceof Error ? error.message : "Your rating could not be saved." } }));
      return false;
    } finally { busy.current.delete(id); }
  };
  return <Context.Provider value={{ enabled, entries, save }}>{children}</Context.Provider>;
}

export type SegmentRatingProps = { publicationID?: string; resolvePublication?: () => Promise<string>; playID?: string; positionMS?: number; initialRating?: SegmentRatingRecord; context?: () => { play_id?: string; position_ms?: number } };
export function SegmentRating({ publicationID, resolvePublication, playID, positionMS, initialRating, context }: SegmentRatingProps) {
  const ratings = useContext(Context);
  const returnFocus = useRef<HTMLButtonElement | null>(null);
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<SegmentRatingInput>({ rating: "none" });
  const [linked, setLinked] = useState(false);
  const [draftPublication, setDraftPublication] = useState<string>();
  const externalPublication = resolvePublication ? undefined : publicationID;
  const identity = `${externalPublication ?? "history"}:${playID ?? ""}:${ratings.enabled}`;
  const interaction = useRef({ identity, revision: 0 });
  if (interaction.current.identity !== identity) interaction.current = { identity, revision: interaction.current.revision + 1 };
  useEffect(() => () => { interaction.current.revision++; }, []);
  const [resolved, setResolved] = useState<string>();
  const [resolving, setResolving] = useState(false);
  const [resolveError, setResolveError] = useState("");
  const resolvingRef = useRef(false);
  const effectivePublication = publicationID ?? resolved;
  const entry = effectivePublication ? ratings.entries[effectivePublication] : undefined;
  // Busy thumbs stay focusable when the details sheet is dismissed during a save.
  const busy = entry?.pending || resolving;
  const value = entry?.value ?? initialRating;
  useEffect(() => { setOpen(false); setLinked(false); }, [externalPublication, playID, ratings.enabled]);
  if (!ratings.enabled || (!publicationID && !resolvePublication)) return null;
  const save = (input: SegmentRatingInput) => effectivePublication ? ratings.save(effectivePublication, input) : Promise.resolve(false);
  const vote = async (rating: RatingValue) => {
    const input: SegmentRatingInput = { rating: value?.rating === rating ? "none" : rating, ...context?.(), ...(playID ? { play_id: playID } : {}), ...(positionMS !== undefined ? { position_ms: Math.max(0, Math.round(positionMS)) } : {}) };
    if (resolvingRef.current) return;
    const revision = ++interaction.current.revision;
    setDraft(input); setLinked(false); setResolveError("");
    let publication = effectivePublication;
    if (!publication && resolvePublication) {
      resolvingRef.current = true; setResolving(true);
      try { publication = await resolvePublication(); if (revision !== interaction.current.revision) return; setResolved(publication); }
      catch (error) { setResolveError(error instanceof ApiError && error.status === 404 ? "Rating unavailable for this older recording." : "Could not load this recording. Tap a thumb to try again."); return; }
      finally { resolvingRef.current = false; setResolving(false); }
    }
    if (publication) {
      input.rating = (ratings.entries[publication]?.value ?? value)?.rating === rating ? "none" : rating;
      setDraft(input); setDraftPublication(publication);
      if (await ratings.save(publication, input) && revision === interaction.current.revision) setOpen(input.rating !== "none");
    }
  };
  const chooseReason = (id: string) => {
    const selected = draft.reasons ?? [];
    const next = { ...draft, reasons: selected.includes(id) ? selected.filter(value => value !== id) : [...selected, id] };
    setDraft(next);
    if ((id === "fact_wrong" || id === "audio_problem") && !selected.includes(id)) setLinked(true);
  };
  return <div className="segment-rating">
    <span>Was this useful?</span><div className="segment-rating-buttons">{(["up", "down"] as const).map(rating => <Button key={rating} variant={value?.rating === rating ? "default" : "outline"} size="icon" aria-disabled={busy} aria-label={rating === "up" ? "Useful" : "Not useful"} aria-pressed={value?.rating === rating} onClick={event => { if (busy) return; returnFocus.current = event.currentTarget; void vote(rating); }}>{rating === "up" ? <ThumbsUp weight={value?.rating === rating ? "fill" : "regular"} /> : <ThumbsDown weight={value?.rating === rating ? "fill" : "regular"} />}</Button>)}</div>
    {resolving && <span role="status">Loading this recording…</span>}
    {resolveError && <div role="alert" className="segment-rating-error">{resolveError}<ReportProblemButton fromError /></div>}
    {entry?.pending && <span role="status">Saving rating…</span>}
    {value?.report_created && !open && <span role="status">Your problem report was received.</span>}
    {entry?.error && <div role="alert" className="segment-rating-error">{entry.error}<Button variant="outline" onClick={() => { if (entry.retry) { const revision = ++interaction.current.revision; setDraft(entry.retry); setDraftPublication(effectivePublication); void save(entry.retry).then(saved => { if (saved && revision === interaction.current.revision && entry.retry?.rating !== "none") setOpen(true); }); } }}>Retry rating</Button><ReportProblemButton fromError /></div>}
    <Dialog open={open} onOpenChange={setOpen}><DialogContent className="segment-rating-sheet" onCloseAutoFocus={event => { event.preventDefault(); returnFocus.current?.focus(); }}><DialogHeader><DialogTitle>{linked ? "Tell us about the problem" : draft.rating === "up" ? "What worked for you?" : "What could be better?"}</DialogTitle><DialogDescription>Your vote is saved. Reasons and a note are optional.</DialogDescription></DialogHeader>
      <div className="segment-rating-reasons">{[...(reasons[draft.rating === "up" ? "up" : "down"]), ["other", "Other"]].map(([id, label]) => <button type="button" key={id} aria-pressed={draft.reasons?.includes(id) ?? false} onClick={() => chooseReason(id)}>{label}</button>)}</div>
      {linked && <div className="segment-rating-context"><p>Add details to help us review this story. Your place in it is attached.</p><p>Position: {Math.floor((draft.position_ms ?? 0) / 1000)} seconds</p><details><summary>View details</summary><p>Publication: {draftPublication}</p><p>Play: {draft.play_id || "No saved play"}</p></details></div>}
      <label className="segment-rating-note">{linked ? "What happened?" : "Add a note (optional)"}<textarea rows={3} value={draft.note ?? ""} onChange={event => setDraft(value => ({ ...value, note: Array.from(event.target.value).slice(0, RatingNoteMax).join("") }))} /></label>
      {value?.report_created && <p role="status">Your problem report was received.</p>}
      {entry?.error && <div role="alert">{entry.error}<ReportProblemButton fromError /></div>}
      <div className="segment-rating-actions"><Button disabled={entry?.pending} onClick={() => { if (draftPublication) { const revision = interaction.current.revision; void ratings.save(draftPublication, draft).then(saved => { if (saved && revision === interaction.current.revision) setOpen(false); }); } }}>Save details</Button><Button variant="ghost" onClick={() => setOpen(false)}>Skip reasons</Button></div><p className="segment-rating-caption">Closing this sheet keeps your vote. Audio keeps playing.</p>
    </DialogContent></Dialog>
  </div>;
}

/** Resolve only the server's exact station/segment publication; old history can be unavailable. */
export function HistorySegmentRating({ stationID, segmentID }: { stationID: string; segmentID: string }) {
  const { entries } = useContext(Context);
  const reporter = useReporter();
  const identity = `${stationID}:${segmentID}`;
  const knownPublication = Object.values(entries).find(entry => entry.value?.station_id === stationID && entry.value?.segment_id === segmentID)?.value?.publication_id;
  return <SegmentRating key={identity} publicationID={knownPublication} context={() => {
    const snapshot = reporter?.snapshot();
    return snapshot?.segment_id === segmentID && snapshot.station_id === stationID
      ? { play_id: snapshot.context.play_id, position_ms: snapshot.context.position_ms }
      : { position_ms: 0 };
  }} resolvePublication={async () => {
    const value = await finiteAPI.coverage(stationID, segmentID, new AbortController().signal);
    return value.publication_id;
  }} />;
}
