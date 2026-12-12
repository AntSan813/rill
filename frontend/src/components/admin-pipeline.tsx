import { ReportProblemButton } from "@/components/listener-reporter";
import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import { ArrowRight, CaretRight, CheckCircle, MagnifyingGlass, WarningCircle } from "@phosphor-icons/react";
import { PageSection } from "@/components/page-header";
import { AdminInspect, type InspectKind } from "@/components/admin-inspect";
import { Input } from "@/components/ui/input";
import { published } from "@/lib/format";
import { isPreviewReview } from "@/lib/provenance";
import { conversationReview, pipelineExplanation, productionProblem, sourceFailure } from "@/lib/pipeline-copy";
import type { Channel, Pipeline, PipelineEvent, PipelineFlow, Show, SourceConfig, Story, StoryDetail } from "@/lib/models";

const when = (value?: string) => value ? published(value) : "Not yet";
const plural = (count: number, one: string, many = `${one}s`) => `${count} ${count === 1 ? one : many}`;
const stopped = (snapshot: Pipeline) => snapshot.production_stopped || snapshot.news.production_block === "production_stopped";

/** The latest moment any source check started or finished. */
function lastChecked(snapshot: Pipeline) {
  return snapshot.fetches.map(run => run.finished_at || run.started_at).filter(Boolean).sort().at(-1);
}

function checkedAgo(value: string, at: string) {
  const minutes = Math.max(0, Math.floor((Date.parse(at) - Date.parse(value)) / 60_000));
  return minutes < 1 ? "just now" : minutes < 60 ? `${plural(minutes, "minute")} ago` : minutes < 1440 ? `${plural(Math.floor(minutes / 60), "hour")} ago` : `on ${when(value)}`;
}

type Attention = { key: string; kind: "source" | "story" | "production" | "checking"; sentence: string; source?: SourceConfig; storyId?: string };

/** Read-only problems and the existing destinations for resolving them. */
function attentionItems(snapshot: Pipeline, flow: PipelineFlow | null, stationName?: string): Attention[] {
  const items: Attention[] = [];
  const sources = new Map(snapshot.sources.map(source => [source.id, source]));
  const failing = new Set<string>();
  for (const connection of snapshot.connections) {
    const source = sources.get(connection.source_id);
    if (!connection.error || !connection.enabled || !source?.enabled || failing.has(source.id)) continue;
    failing.add(source.id);
    items.push({ key: `source-${source.id}`, kind: "source", source, sentence: `${source.name} is failing: ${sourceFailure(connection.error)}.` });
  }
  const unfinished = new Set<string>();
  for (const attempt of flow?.unfinished_segments || []) {
    if (unfinished.has(attempt.story_id)) continue;
    unfinished.add(attempt.story_id);
    items.push({ key: `story-${attempt.story_id}`, kind: "story", storyId: attempt.story_id, sentence: `The conversation for “${attempt.title || "Untitled story"}” didn’t finish.` });
  }
  if (stopped(snapshot)) items.push({ key: "production", kind: "production", sentence: "Production is stopped, so new conversations cannot be made." });
  else if (snapshot.news.production_error) items.push({ key: "production", kind: "production", sentence: `${stationName ? `${stationName}: ` : ""}${productionProblem(snapshot.news.production_block)}.` });
  if (snapshot.news.error) items.push({ key: "checking", kind: "checking", sentence: "Sources could not be checked." });
  return items;
}

/** One answer under the title; unknown/stale counts stay explicit. */
export function PipelineHealth({ snapshot, flow, error = "", flowError = "", stationName }: { snapshot: Pipeline; flow: PipelineFlow | null; error?: string; flowError?: string; stationName?: string }) {
  const attention = attentionItems(snapshot, flow, stationName);
  const sources = attention.filter(item => item.kind === "source").length;
  const unfinished = flow?.segments_unfinished || 0;
  let state = "healthy", sentence: string;
  if (error) { state = "problems"; sentence = "Needs attention: the current status could not be checked."; }
  else if (stopped(snapshot)) { state = "paused"; sentence = "Paused: production is stopped."; }
  else if (attention.length || unfinished) {
    state = "problems";
    sentence = sources ? `Needs attention: ${plural(sources, "source")} ${sources === 1 ? "is" : "are"} failing${unfinished ? ` and ${plural(unfinished, "conversation")} didn’t finish` : ""}.`
      : unfinished ? `Needs attention: ${plural(unfinished, "conversation")} didn’t finish.`
      : snapshot.news.production_error ? `Needs attention: new conversations${stationName ? ` for ${stationName}` : ""} are blocked.` : "Needs attention: sources could not be checked.";
  } else if (!snapshot.news.enabled) { state = "paused"; sentence = "Paused: automatic source checks are off."; }
  else if (flowError) { state = "problems"; sentence = "Needs attention: the last 24 hours could not be checked."; }
  else if (!flow) { state = "checking"; sentence = "Checking how many conversations were made in the last 24 hours…"; }
  else {
    const checked = lastChecked(snapshot);
    sentence = !checked && !flow.segments_made ? "Waiting for the first source check." : `Working: ${plural(flow.segments_made, "conversation")} written in the last 24 hours${checked ? `, last source check ${checkedAgo(checked, snapshot.at)}` : ", sources have not been checked yet"}.`;
  }
  return <span className="pipeline-health" data-state={state} role="status"><span className="status-dot" aria-hidden="true" />{sentence}</span>;
}

function Flow({ flow, error }: { flow: PipelineFlow | null; error: string }) {
  if (error) return <p className="page-empty" role="alert">The last 24 hours could not be loaded.<ReportProblemButton fromError /></p>;
  if (!flow) return <p className="page-empty" role="status">Counting the last 24 hours…</p>;
  const steps = [
    { key: "checks", text: <>Checked <strong>{flow.sources_checked} of {plural(flow.sources_total, "source")}</strong></> },
    { key: "articles", text: <>Found <strong>{plural(flow.reports, "new or updated article")}</strong></> },
    { key: "stories", text: <>Updated <strong>{plural(flow.stories_updated, "story", "stories")}</strong></> },
    { key: "writing", text: <>Wrote <strong>{plural(flow.segments_made, "conversation")}</strong></> },
    ...(flow.segments_unfinished ? [{ key: "unfinished", text: <><strong>{plural(flow.segments_unfinished, "conversation")}</strong> didn’t finish</>, problem: true }] : []),
  ];
  return <ol className="pipeline-flow" aria-label="Last 24 hours">{steps.map(step => <li key={step.key} data-problem={"problem" in step && step.problem || undefined}>{step.text}</li>)}</ol>;
}

function RightNow({ snapshot, flow }: { snapshot: Pipeline; flow: PipelineFlow | null }) {
  const lines: string[] = [];
  if (snapshot.news.refreshing) {
    const names = [...new Set(snapshot.fetches.filter(run => !run.finished_at).map(run => run.source_name))];
    lines.push(names.length ? `Checking ${names.join(", ")}.` : "Checking sources.");
  }
  if (flow?.segments_in_progress) lines.push(`${plural(flow.segments_in_progress, "conversation")} ${flow.segments_in_progress === 1 ? "is" : "are"} being written.`);
  else if (snapshot.news.producing) lines.push("Writing conversations.");
  if (!lines.length) {
    if (stopped(snapshot)) lines.push("New conversations are paused.");
    else if (!snapshot.news.enabled) lines.push("Automatic source checks are paused.");
    else if (snapshot.news.next_check && Date.parse(snapshot.news.next_check) > Date.parse(snapshot.at)) lines.push(`Idle until the next check at ${when(snapshot.news.next_check)}.`);
    else lines.push("Idle.");
  }
  return <ul className="pipeline-now">{lines.map(line => <li key={line}>{line}</li>)}</ul>;
}

const eventKind = (event: PipelineEvent): InspectKind => event.story_id ? "story" : event.fetch_id ? "fetch" : event.report_id ? "report" : event.show_id ? "edition" : event.topic_id ? "topic" : event.source_id ? "source" : "data";
const inspectable = (event: PipelineEvent) => !!(event.story_id || event.fetch_id || event.report_id || event.show_id || event.topic_id || event.source_id);
const inspectLabels: Partial<Record<InspectKind, string>> = { fetch: "source check", report: "article", edition: "saved queue", data: "activity" };
const eventTitles: Record<string, string> = {
  source_fetching: "Checking source", source_success: "Source checked", source_error: "Source check did not finish", source_stale: "Source settings changed during a check", source_saved: "Source settings saved",
  topic_saved: "Topic settings saved", connection_saved: "Source schedule saved", report_unclassified: "Article saved without a matching topic",
  story_created: "Story started", story_development: "New development", story_evidence: "More reporting added", story_classified: "Topic changed", story_selected: "Story chosen for listening",
  story_match_waiting: "Waiting to match an article",
  segment_writing: "Writing conversation", segment_reviewing: "Checking conversation", segment_ready: "Conversation written", segment_cached: "Saved conversation reused",
  edition_published: "Station queue saved", edition_failed: "Station queue did not finish", creator_publication: "Owner’s conversation published",
};

function activityDetail(event: PipelineEvent, snapshot: Pipeline, stories: Story[]) {
  const story = stories.find(story => story.id === event.story_id);
  const source = snapshot.sources.find(source => source.id === event.source_id);
  const topic = snapshot.topics.find(topic => topic.id === event.topic_id);
  if (event.kind === "story_match_waiting") return "Story matching will be tried at a later source check.";
  if (event.kind === "source_error") return source ? `${source.name}: ${sourceFailure(event.message)}.` : "The source could not be checked.";
  if (event.kind.startsWith("source_")) return source?.name;
  if (["story_created", "story_development", "story_evidence", "story_classified"].includes(event.kind)) return `${story ? `${story.title}. ` : ""}${pipelineExplanation(event.message)}`;
  if (event.story_id) return story?.title;
  if (event.kind === "topic_saved") return topic?.name;
  if (event.kind === "connection_saved") return [source?.name, topic?.name].filter(Boolean).join(" · ");
  if (event.kind === "edition_published") {
    const count = snapshot.editions.find(show => show.id === event.show_id)?.items.length;
    return count === undefined ? undefined : `${plural(count, "conversation")} added to the queue.`;
  }
  return undefined;
}

/** Health/actions first; the story explanation and optional log follow. */
export function PipelineOverview({ snapshot, stories, flow, flowError, openStory, openSource, openEvent, stationName }: {
  snapshot: Pipeline; stories: Story[]; flow: PipelineFlow | null; flowError: string; stationName?: string;
  openStory: (id: string) => void; openSource: (source: SourceConfig) => void; openEvent: (event: PipelineEvent) => void;
}) {
  const [query, setQuery] = useState(""), [eventFilter, setEventFilter] = useState("all");
  const attention = attentionItems(snapshot, flow, stationName);
  const matches = stories.filter(story => `${story.title} ${story.summary}`.toLowerCase().includes(query.trim().toLowerCase())).slice(0, 6);
  const events = snapshot.events.filter(event => eventFilter === "all" || (eventFilter === "errors" ? event.kind.endsWith("error") || event.kind.endsWith("failed") : eventFilter === "stories" ? event.kind.startsWith("story_") : event.kind.startsWith("segment_") || event.kind.startsWith("edition_")));
  return <div className="page-sections pipeline-overview">
    <PageSection title="Needs you" className="pipeline-attention">
      {attention.length ? <ul className="pipeline-problems">{attention.map(item => <li key={item.key}><WarningCircle aria-hidden="true" /><p>{item.sentence}</p>
        {item.source ? <button type="button" onClick={() => openSource(item.source!)}>Edit source<ArrowRight /></button>
          : item.storyId ? <button type="button" onClick={() => openStory(item.storyId!)}>Open story<ArrowRight /></button>
          : <Link to={item.kind === "production" ? "/admin/production" : "/admin/sources"}>{item.kind === "production" ? "Production" : "Sources & topics"}<ArrowRight /></Link>}
      </li>)}</ul> : <p className="pipeline-all-clear" data-state={flowError ? "problem" : !flow ? "checking" : "clear"}>{flow && !flowError ? <CheckCircle aria-hidden="true" /> : <WarningCircle aria-hidden="true" />}{flowError ? "Conversation checks could not be loaded." : !flow ? "Checking for unfinished conversations…" : "Nothing needs attention."}{flowError && <ReportProblemButton fromError />}</p>}
    </PageSection>
    <PageSection title="Last 24 hours"><Flow flow={flow} error={flowError} /></PageSection>
    <PageSection title="Right now"><RightNow snapshot={snapshot} flow={flowError ? null : flow} /></PageSection>
    <PageSection title="How a story was made">
      <div className="pipeline-search"><MagnifyingGlass aria-hidden="true" /><Input value={query} onChange={event => setQuery(event.target.value)} placeholder="Find a story" aria-label="Find a story in admin" /></div>
      {matches.length ? <ul className="pipeline-stories">{matches.map(story => <li key={story.id}><button type="button" onClick={() => openStory(story.id)}>
        <span><strong>{story.title}</strong><small>{plural(story.sources.length, "article")}{story.labels.length ? ` · ${story.labels.join(", ")}` : ""}</small></span><CaretRight aria-hidden="true" />
      </button></li>)}</ul> : <p className="page-empty">{stories.length ? "No story matches that search." : "Stories appear when an article matches a topic."}</p>}
    </PageSection>
    <details className="page-section pipeline-activity">
      <summary><span><strong>Activity log</strong><small>{plural(snapshot.events.length, "recent step")}</small></span><CaretRight aria-hidden="true" /></summary>
      <div className="pipeline-activity-body">
        <select aria-label="Filter pipeline activity" value={eventFilter} onChange={event => setEventFilter(event.target.value)}><option value="all">All steps</option><option value="stories">Stories</option><option value="production">Production</option><option value="errors">Errors</option></select>
        <div className="admin-activity" role="log" aria-live="off">{events.slice(0, 24).map(event => {
          const detail = activityDetail(event, snapshot, stories), kind = eventKind(event);
          return <button key={event.id} onClick={() => openEvent(event)} disabled={!inspectable(event)}><span className="activity-dot" /><span><strong>{eventTitles[event.kind] || "Activity recorded"}</strong>{detail && <p>{detail}</p>}<small>{when(event.at)}</small></span>{inspectable(event) && <AdminInspect kind={kind} label={inspectLabels[kind]} />}</button>;
        })}{!events.length && <p className="page-empty">No matching activity yet.</p>}</div>
      </div>
    </details>
  </div>;
}

function Step({ title, description, children }: { title: string; description?: string; children: ReactNode }) {
  return <li className="trace-step"><div className="trace-step-head"><h3>{title}</h3></div>{description && <p className="trace-step-description">{description}</p>}{children}</li>;
}

/** The saved story/script history; queue membership is not proof of airing. */
export function StoryTrace({ detail, editions, activeShowId, channel, open }: { detail: StoryDetail; editions: Show[]; activeShowId: string; channel: Channel | null; open: (kind: "report" | "story" | "edition", id: string) => void }) {
  const segmentIds = new Set(detail.segments.map(segment => segment.id));
  const shows = editions.filter(edition => edition.items.some(item => segmentIds.has(item.segment_id) || item.story_id === detail.story.id));
  const versions = [...detail.versions].sort((a, b) => a.version - b.version);
  const outlets = [...new Set(detail.story.sources.map(article => article.publisher))];
  return <div className="pipeline-detail story-trace">
    {detail.story.labels?.length > 0 && <p className="settings-help">Topics: {detail.story.labels.join(", ")}</p>}
    <ol className="trace-steps">
      <Step title={detail.story.sources.length ? `Found in ${plural(detail.story.sources.length, "article")}` : "No source articles saved"} description={outlets.join(", ")}>
        {!!detail.story.sources.length && <details><summary>Read articles</summary>{detail.story.sources.map(article => <button key={article.id} className="detail-link" onClick={() => open("report", article.id)}>{article.publisher}: {article.title}<AdminInspect kind="report" label="article" /></button>)}</details>}
      </Step>
      <Step title={versions.length > 1 ? `Updated ${versions.length === 2 ? "once" : `${versions.length - 1} times`}` : "First reporting saved"}>
        {versions.map(version => <article className="detail-revision" key={version.version}>
          <span className="trace-date">{version.version === 1 ? "First reporting" : `Update ${version.version}`} · {when(version.updated_at)}</span>
          <h4>{version.change_kind === "development" ? "New development" : version.change_kind === "classification" ? "Topic changed" : "More reporting added"}</h4>
          <p>{pipelineExplanation(version.change_reason || "", "Earlier reporting saved.")}</p>
          <details><summary>Read summary and articles</summary><p>{version.summary}</p>{version.sources.map(article => <button key={article.id} className="detail-link" onClick={() => open("report", article.id)}>{article.publisher}: {article.title}<AdminInspect kind="report" label="article" /></button>)}</details>
        </article>)}
        {!versions.length && <p className="page-empty">No earlier updates saved.</p>}
      </Step>
      <Step title={detail.segments.length ? `${plural(detail.segments.length, "conversation")} written` : "No conversation written yet"}>
        {detail.segments.map(segment => <article className="detail-revision" key={segment.id}>
          <h4>{isPreviewReview(segment.review) ? "A source excerpt preview for " : segment.mode === "authored" ? "A saved conversation for " : ""}{segment.hosts.map(host => host.name).join(" & ") || "The hosts"}{!isPreviewReview(segment.review) && segment.mode !== "authored" ? " wrote a conversation" : ""}{segment.estimated_seconds > 0 ? `, about ${plural(Math.max(1, Math.round(segment.estimated_seconds / 60)), "minute")} long` : ""}.</h4>
          <p className="trace-date">From Update {segment.story_version} · {when(segment.created_at)}</p>
          <details><summary>Read conversation</summary>
            <p className="settings-help">{({ new: "First conversation", update: "Updated conversation", recap: "Saved conversation", authored: "Authored conversation" })[segment.mode]} · {conversationReview(segment.review)}</p>
            {!!segment.memories?.length && <details><summary>Dated background for the hosts</summary>{segment.memories.map(memory => <article key={memory.story_id}><h4>{memory.title}</h4><p className="settings-help">As of {when(memory.as_of)} · {pipelineExplanation(memory.reason, "Related reporting")}</p><p>{memory.summary}</p></article>)}</details>}
            {segment.turns.map((turn, index) => <p key={index}><strong>{segment.hosts.find(host => host.id === turn.host_id)?.name || "Host"}: </strong>{turn.text}</p>)}
          </details>
        </article>)}
      </Step>
      <Step title={shows.length ? "Added to the station queue" : "Not in a recent station queue"}>
        {shows.map(show => <button key={show.id} className="detail-link" onClick={() => open("edition", show.id)}>{show.id === activeShowId ? "Queued" : "Saved"}{channel && show.channel_id === channel.id ? ` for ${channel.name}` : " for a station"} · {when(show.created_at)}<AdminInspect kind="edition" label="saved queue" /></button>)}
      </Step>
    </ol>
  </div>;
}
