import { useEffect, useMemo, useState } from "react";
import { TurnTrack } from "@/components/turn-track";
import { stageHosts } from "@/components/player-stage";
import type { Host, Segment, Turn } from "@/lib/models";
import { clock } from "@/lib/renderers/turn-track";
import { recordingTrack, scriptTrack, type ScriptTrack } from "@/lib/script-track";
import { stageStory } from "@/lib/stage-story";
import { loadedVoiceMap } from "@/lib/voice-map";

/** What the Studio track's marks mean. Host changes and edits appear only against a published transcript. */
export function TrackLegend({ compared, editing = false }: { compared: boolean; editing?: boolean }) {
  return <p className="track-legend">
    {compared && <><span><i className="legend-edited" aria-hidden="true" />Edited since publication</span><span><i className="legend-moved" aria-hidden="true" />Host changed</span></>}
    {editing && <span><i className="legend-current" aria-hidden="true" />Turn you are editing</span>}
  </p>;
}

const describe = (track: ScriptTrack, hosts: readonly [string, string]) => `${track.turns.length} turns, about ${clock(track.seconds)}${track.changed ? `, ${track.changed} changed since publication` : ""}. ${hosts[0]} ${track.shares[0]}%, ${hosts[1]} ${track.shares[1]}%.`;

/** The draft editor's overview: every turn by estimated speaking time, marked against the published transcript. */
export function DraftTurnTrack({ turns, hosts, published, current }: { turns: Turn[]; hosts: Host[]; published?: Turn[] | null; current?: number }) {
  const names = stageHosts(hosts), ids = hosts.map(host => host.id).join("\n");
  const track = useMemo(() => scriptTrack(turns, ids.split("\n"), { published, current }), [turns, ids, published, current]);
  return <div className="script-track-overview">
    <p className="script-track-meta">About {clock(track.seconds)}, estimated from word count · {names[0]} {track.shares[0]}% · {names[1]} {track.shares[1]}%{published ? ` · ${track.changed} ${track.changed === 1 ? "turn" : "turns"} changed` : ""}</p>
    <TurnTrack model={track} hosts={names} label={`Host turns: ${describe(track, names)}`} />
    <TrackLegend compared={!!published} editing={current !== undefined} />
  </div>;
}

/** Publication review: the published transcript and this draft on one scale, so length changes read at a glance. */
export function ReviewTurnTracks({ turns, hosts, published, revision }: { turns: Turn[]; hosts: Host[]; published?: Segment | null; revision: number }) {
  const names = stageHosts(hosts), ids = hosts.map(host => host.id);
  const before = useMemo(() => published ? scriptTrack(published.turns, ids) : null, [published, ids.join("\n")]);
  const after = useMemo(() => scriptTrack(turns, ids, { published: published?.turns }), [turns, published, ids.join("\n")]);
  const scale = Math.max(before?.seconds || 0, after.seconds);
  const shared = useMemo(() => ({ before: before && { ...before, scale }, after: { ...after, scale } }), [before, after, scale]);
  return <div className="script-track-review">
    {shared.before && <><p className="script-track-meta">Published{published?.script_revision ? `, revision ${published.script_revision}` : ""} · about {clock(shared.before.seconds)}</p>
      <TurnTrack model={shared.before} hosts={names} label={`Published transcript: ${describe(shared.before, names)}`} compact /></>}
    <p className="script-track-meta">This draft, revision {revision} · about {clock(after.seconds)}{published ? ` · ${after.changed} ${after.changed === 1 ? "turn" : "turns"} changed` : ""}</p>
    <TurnTrack model={shared.after} hosts={names} label={`This draft: ${describe(after, names)}`} compact />
    <TrackLegend compared={!!published} />
  </div>;
}

/** A published transcript's turns: measured from the voice map when this version's
 * recording has played in this session, otherwise estimated from word count.
 * Reading makes no recording or voice-map request. */
export function TranscriptTurnTrack({ segment }: { segment: Segment }) {
  const [measured, setMeasured] = useState<ReturnType<typeof recordingTrack> | null>(null);
  const names = stageHosts(segment.hosts), ids = segment.hosts.map(host => host.id);
  useEffect(() => {
    let current = true;
    setMeasured(null);
    loadedVoiceMap(segment.id)?.then(map => { if (current) setMeasured(recordingTrack(stageStory(segment, ids, map, 0))); }, () => { /* The estimate stays. */ });
    return () => { current = false; };
  }, [segment.id]);
  const estimate = useMemo(() => scriptTrack(segment.turns, ids), [segment.turns, ids.join("\n")]);
  return <div className="script-track-overview">
    <p className="script-track-meta">{measured ? `Measured from the recording · ${clock(measured.scale)}` : `About ${clock(estimate.seconds)}, estimated from word count`}</p>
    <TurnTrack model={measured || estimate} hosts={names} label={measured ? `Who speaks when, measured from the recording: ${segment.turns.length} turns, ${clock(measured.scale)}.` : `Who speaks when: ${describe(estimate, names)}`} />
  </div>;
}
