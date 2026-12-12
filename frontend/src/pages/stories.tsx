import { useEffect, useRef, useState } from "react";
import { useLocation } from "react-router";
import { ArrowClockwise, Books, MagnifyingGlass } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { AirIndicator } from "@/components/studio";
import { StoryListenButton } from "@/components/story-listen-button";
import { StoryCover } from "@/components/story-cover";
import { PageHeader } from "@/components/page-header";
import { useStoryArrivals } from "@/hooks/use-story-arrivals";
import { dayLabel, isSpecificTopic, storyTopic, timeOfDay } from "@/lib/format";
import type { Story } from "@/lib/api";
import { useShell } from "@/shell-context";
import "./stories.css";

/** Stories arrive newest first; consecutive stories from one calendar day share a heading. */
function byDay(stories: Story[]) {
  const days: { label: string; stories: Story[] }[] = [];
  for (const story of stories) {
    const label = dayLabel(story.latest_published_at);
    const last = days.at(-1);
    if (last?.label === label) last.stories.push(story);
    else days.push({ label, stories: [story] });
  }
  return days;
}

export function StoriesPage() {
  const shell = useShell();
  const location = useLocation();
  const { stories, channel, libraryBusy, nowPlaying, player, controls } = shell;
  const [query, setQuery] = useState("");
  const [label, setLabel] = useState("All");
  const search = useRef<HTMLInputElement | null>(null);
  const results = useRef<HTMLDivElement>(null);
  const [reveal, setReveal] = useState(0);
  useStoryArrivals(results, channel?.id, stories.map(story => story.id), undefined, reveal);
  // Arriving here is the explicit request to see the newest reporting.
  useEffect(() => { shell.showIncomingStories(); }, []);
  useEffect(() => { if ((location.state as { focusSearch?: boolean } | null)?.focusSearch) search.current?.focus(); }, [location.key]);
  useEffect(() => { setQuery(""); setLabel("All"); }, [channel?.id]);
  const needle = query.trim().toLowerCase();
  const filtered = stories.filter(story =>
    (label === "All" || story.labels.includes(label)) &&
    `${story.title} ${story.summary} ${story.sources.map(source => source.publisher).join(" ")}`.toLowerCase().includes(needle));
  const filters = ["All", ...Array.from(new Set(stories.flatMap(story => story.labels))).filter(isSpecificTopic).sort()];
  const searching = !!needle || label !== "All";
  // The story in the player, while it is playing or paused (not merely loaded).
  const airing = player.phase === "playing" || player.phase === "paused" ? nowPlaying.segment?.story_id : undefined;
  const playing = player.phase === "playing";
  return (
    <section className="story-library">
      <PageHeader title="Stories" status={`${filtered.length} ${filtered.length === 1 ? "story" : "stories"}`}
        actions={shell.hasIncomingStories && <Button variant="outline" className="incoming-stories" onClick={() => { setReveal(value => value + 1); shell.showIncomingStories(); }}><ArrowClockwise />Show new stories</Button>} />
      <div className="library-toolbar">
        <div className="search-input">
          <MagnifyingGlass />
          <Input ref={search} aria-label="Search the story library" placeholder="Search stories or publishers" value={query} onChange={event => setQuery(event.target.value)} />
        </div>
        <div className="filter-list" role="group" aria-label="Filter by topic">
          {filters.map(filter => <button key={filter} aria-pressed={label === filter} onClick={() => setLabel(filter)}>{filter}</button>)}
        </div>
      </div>
      {!filtered.length ? (
        <div className="library-empty">
          <Books />
          <h2>{searching ? "No stories match this search." : "Your stories are on the way."}</h2>
          {searching && <p>Try another search or topic.</p>}
        </div>
      ) : (
        <div className="library-results" ref={results} role="region" aria-label="Story results">
          {byDay(filtered).map(day => (
            <div key={day.label} className="library-day">
              <h2>{day.label}</h2>
              <ol className="library-list">
                {day.stories.map(story => {
                  const onAir = story.id === airing, aired = !!story.latest_segment_id, busy = libraryBusy === story.id;
                  const title = `story-title-${story.id}`;
                  return (
                    <li key={story.id} className="library-story" data-arrival-id={story.id} aria-current={onAir ? "true" : undefined}>
                      <div className="library-art">
                        <StoryCover identity={story.id} />
                        <StoryListenButton aired={aired} onAir={onAir} playing={playing} busy={busy || player.phase === "preparing" && nowPlaying.segment?.story_id === story.id} describedBy={title} onToggle={controls.toggle} onListen={() => void shell.openStory(story, true)} />
                      </div>
                      <div className="library-story-body">
                        <h3 id={title}><button className="library-title" onClick={event => void shell.openStory(story, false, event.currentTarget)} disabled={busy}>{story.title}</button></h3>
                        <p>{story.summary || "Open the source to follow this story."}</p>
                        <div className="library-meta">
                          {onAir && <span className="library-now"><AirIndicator playing={playing} />{playing ? "Playing" : "Paused"}</span>}
                          {story.sources[0] && <span className="library-publisher">{story.sources[0].publisher}</span>}
                          <time dateTime={story.latest_published_at}>{timeOfDay(story.latest_published_at)}</time>
                          <span>{storyTopic(story)}</span>
                          {!aired && <span>Not aired yet</span>}
                          <button className="library-source-link" onClick={event => void shell.openStory(story, false, event.currentTarget)} disabled={busy}>
                            {story.sources.length} {story.sources.length === 1 ? "source" : "sources"}
                          </button>
                        </div>
                      </div>
                    </li>
                  );
                })}
              </ol>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
