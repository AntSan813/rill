import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useId, useRef, useState } from "react";
import { ArrowSquareOut, BookOpen, PencilSimple, Play } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { StoryCover } from "@/components/story-cover";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { CreatorReview } from "@/components/creator-review";
import { ShareLink } from "@/components/share-link";
import { SegmentFeedback } from "@/components/segment-feedback";
import { StoryReferences } from "@/components/story-references";
import { TranscriptTurnTrack } from "@/components/script-turn-track";
import { FullerEvidenceReadback } from "@/components/fuller-evidence";
import { revealStoryReference, storyReferenceAnchor } from "@/lib/story-reference-links";
import { creatorAPI } from "@/lib/creator-api";
import { ApiError, published, type Channel, type CreatorPublication, type Publication, type Segment } from "@/lib/api";
import { privateReach } from "@/lib/access";
import { hostSlot } from "@/lib/voice-levels";

const message = (error: unknown) => error instanceof Error ? error.message : "The publication could not be loaded.";
const hasDate = (date?: string) => !!date && !date.startsWith("0001-");
const stateName = (value: Publication) => hasDate(value.withdrawn_at) ? "Withdrawn" : hasDate(value.superseded_at) ? "Earlier version" : "Current publication";

export function PublicationReadView({ value, station, onPlay, focusHeading = false }: { value: CreatorPublication; station: Channel; onPlay: (segment: Segment) => Promise<void>; focusHeading?: boolean }) {
  const [playing, setPlaying] = useState(false), [error, setError] = useState("");
  const alive = useRef(true);
  const heading = useRef<HTMLHeadingElement | null>(null);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const { publication, segment } = value;
  const referenceScope = useId();
  const storyReferences = publication.story_references || segment.story_references || [];
  useEffect(() => {
    if (!focusHeading || !heading.current) return;
    const container = heading.current.closest<HTMLElement>(".station-detail");
    const block = heading.current.closest<HTMLElement>(".publication-heading") || heading.current;
    heading.current.focus({ preventScroll: true });
    if (container) container.scrollTop += block.getBoundingClientRect().top - container.getBoundingClientRect().top - 20;
  }, [focusHeading, segment.id]);
  const play = async () => {
    setPlaying(true); setError("");
    try { await onPlay(segment); } catch (error) { if (alive.current) setError(message(error)); }
    finally { if (alive.current) setPlaying(false); }
  };
  const citations = [...segment.sources.map(source => ({ id: source.id, title: source.publisher, url: source.url })), ...(segment.references || [])];
  return <article className="publication-read" aria-label="Published segment">
    <div className="publication-heading"><div><span className="eyebrow">{stateName(publication)}</span><h2 ref={heading} tabIndex={focusHeading ? -1 : undefined}>{segment.title}</h2><p>By {publication.author_handle} · Published {published(publication.published_at)}</p></div><div className="publication-read-actions"><ShareLink station={publication.station_id} publication={publication.id} privateTo={publication.audience === "private" ? privateReach(station) : undefined} /><Button disabled={playing || hasDate(publication.withdrawn_at)} onClick={() => void play()}>{playing ? <Loader /> : <Play weight="fill" />}Play segment</Button></div></div>
    <CreatorReview review={publication.review} sourceReview={publication.source_review} />
    <div className="publication-facts"><Badge variant="secondary">{publication.audience === "private" ? privateReach(station) : "Listeners of this shared station"}</Badge><span>Saved version {publication.script_revision} · {segment.hosts.map(host => host.name).join(" & ")}</span></div>
    {publication.correction_review === "pending" && <p className="creator-note">The creator requested a correction review. This is not a verified reporting update.</p>}

    {segment.context && <section className="publication-context"><h3>Story context</h3><p>{segment.context}</p></section>}
    {!!segment.references?.length && <section className="publication-references"><h3>Author references</h3><ul>{segment.references.map((reference, index) => <li key={reference.id || index}><a href={reference.url} target="_blank" rel="noopener noreferrer">{reference.title}<ArrowSquareOut /></a></li>)}</ul></section>}
    {!!segment.sources.length && <section className="publication-references"><h3>Preserved reporting</h3><ul>{segment.sources.map(source => <li key={source.id}><a href={source.url} target="_blank" rel="noopener noreferrer">{source.title}<ArrowSquareOut /></a><small>{source.publisher} · {published(source.published_at)}</small>{source.excerpt && <p>{source.excerpt}</p>}<FullerEvidenceReadback value={source.fuller_evidence} /></li>)}</ul></section>}
    <StoryReferences values={storyReferences} scope={referenceScope} />
    <section className="publication-transcript"><h3>Published transcript</h3><TranscriptTurnTrack segment={segment} />{segment.turns.map((turn, index) => <div className="transcript-turn" data-host={hostSlot(segment.hosts.map(host => host.id), turn.host_id) ?? undefined} key={index}><span className="speaker-monogram" aria-hidden="true">{(segment.hosts.find(host => host.id === turn.host_id)?.name || turn.host_id).slice(0, 1)}</span><div><strong>{segment.hosts.find(host => host.id === turn.host_id)?.name || turn.host_id}</strong><p>{turn.text}</p>{!!turn.source_ids.length && <span className="turn-citations">{turn.source_ids.map(id => { const story = storyReferences.find(value => value.id === id); if (story) return <a key={id} href={`#${encodeURIComponent(storyReferenceAnchor(referenceScope, id))}`} onClick={event => { event.preventDefault(); revealStoryReference(referenceScope, id); }}>{story.title}</a>; const reference = citations.find(value => value.id === id); return reference ? <a key={id} href={reference.url} target="_blank" rel="noopener noreferrer">{reference.title}<ArrowSquareOut /></a> : null; })}</span>}</div></div>)}</section>
    {error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}
    <SegmentFeedback stationId={publication.station_id} segmentId={segment.id} publicationId={publication.id} title={segment.title} />
  </article>;
}

export function StationPublications({ station, onPlay, onEdit, refresh = 0, initialPublication }: { station: Channel; onPlay: (segment: Segment) => Promise<void>; onEdit?: (segment: string, audience: "private" | "community") => void; refresh?: number; initialPublication?: string }) {
  const [publications, setPublications] = useState<Publication[]>([]), [loading, setLoading] = useState(true), [error, setError] = useState("");
  const [selected, setSelected] = useState<CreatorPublication | null>(null), [opening, setOpening] = useState(false), [open, setOpen] = useState(false);
  const [withdrawing, setWithdrawing] = useState(false), [confirmWithdraw, setConfirmWithdraw] = useState(false), [retry, setRetry] = useState(0);
  const request = useRef<AbortController | null>(null);
  useEffect(() => {
    const controller = new AbortController(); setLoading(true); setError("");
    void creatorAPI.publications(station.id, controller.signal).then(values => { if (!controller.signal.aborted) setPublications(values); }).catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [station.id, refresh, retry]);
  useEffect(() => () => request.current?.abort(), []);
  const read = async (id: string) => {
    request.current?.abort(); const controller = new AbortController(); request.current = controller;
    setSelected(null); setError(""); setOpen(true); setOpening(true); setConfirmWithdraw(false);
    try { const value = await creatorAPI.publication(station.id, id, controller.signal); if (!controller.signal.aborted) setSelected(value); }
    catch (error) { if (!controller.signal.aborted) setError(error instanceof ApiError && (error.status === 404 || error.status === 403) ? "This publication is unavailable to your account." : message(error)); }
    finally { if (!controller.signal.aborted) setOpening(false); }
  };
  useEffect(() => { if (initialPublication) void read(initialPublication); }, [station.id, initialPublication]);
  const withdraw = async () => {
    if (!selected) return;
    request.current?.abort(); const controller = new AbortController(); request.current = controller; setWithdrawing(true); setError("");
    try {
      const publication = await creatorAPI.withdraw(station.id, selected.publication.id, controller.signal);
      if (!controller.signal.aborted) { setSelected({ ...selected, publication }); setPublications(values => values.map(value => value.id === publication.id ? publication : value)); setConfirmWithdraw(false); }
    } catch (error) { if (!controller.signal.aborted) setError(message(error)); }
    finally { if (!controller.signal.aborted) setWithdrawing(false); }
  };
  return <section className="station-publications" aria-label="Station publications">
    <SectionHeading title="Published segments" description="Read exact saved versions, then choose what to play." />
    {loading && <p className="creator-note" role="status"><Loader />Loading publications…</p>}
    {error && !open && <p className="voice-form-error" role="alert">{error}<Button variant="ghost" onClick={() => setRetry(value => value + 1)}>Try again</Button><ReportProblemButton fromError /></p>}
    {!loading && !error && !publications.length && <p className="page-empty">No segments have been published here yet.</p>}
    <div className="publication-list">{publications.map(value => <article key={value.id}><StoryCover identity={value.story_id} /><div><span>{stateName(value)} · {value.audience === "private" ? "Private" : "Shared"}</span><h3>{value.story.title}</h3><p>{published(value.published_at)} · By {value.author_handle}</p><CreatorReview review={value.review} sourceReview={value.source_review} /></div><Button variant="outline" onClick={() => void read(value.id)} aria-label={`Read publication ${value.story.title}`}><BookOpen />Read</Button></article>)}</div>
    <Dialog open={open} onOpenChange={value => { setOpen(value); if (!value) { request.current?.abort(); setConfirmWithdraw(false); setError(""); } }}><DialogContent className="studio-dialog creator-publication-dialog" aria-describedby={undefined}><DialogHeader><DialogTitle>Published segment</DialogTitle></DialogHeader><div className="creator-dialog-body">
      {opening && <p className="creator-note" role="status">Loading the exact publication…</p>}
      {selected && <><PublicationReadView value={selected} station={station} onPlay={onPlay} />{(onEdit || station.owned && station.can_edit) && <div className="publication-owner-actions">{onEdit && <Button variant="outline" disabled={station.source_mode === "original_only" && selected.publication.origin !== "creator"} onClick={() => { setOpen(false); onEdit(selected.segment.id, selected.publication.audience === "community" ? "community" : "private"); }}><PencilSimple />Edit as private draft</Button>}{!hasDate(selected.publication.withdrawn_at) && <Button variant="ghost" onClick={() => setConfirmWithdraw(true)}>Withdraw publication</Button>}</div>}{confirmWithdraw && <div className="creator-confirm"><h3>Withdraw this publication?</h3><p>It will stop being available to listeners. The saved version remains readable to you.</p><div><Button variant="outline" disabled={withdrawing} onClick={() => setConfirmWithdraw(false)}>Keep publication</Button><Button variant="destructive" disabled={withdrawing} onClick={() => void withdraw()}>{withdrawing && <Loader />}Confirm withdrawal</Button></div></div>}</>}
      {error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}
    </div></DialogContent></Dialog>
  </section>;
}
