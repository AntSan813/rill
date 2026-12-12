import { useEffect, useState } from "react";
import { insightsAPI, INSIGHT_READ_CONCURRENCY, type InsightAnnotation, type InsightBreakdown, type InsightDefinition, type InsightMetric, type InsightWindow } from "@/lib/insights-api";

export type InsightsView = "overview" | "listening" | "pipeline" | "cost" | "feedback";
const metricIDs: Record<InsightsView, string[]> = {
  overview: ["listeners", "listening_minutes", "plays", "play_completion", "play_skip_rate", "first_audio_wait", "time_to_first_play", "operations_failed", "cost_per_listened_hour", "listener_reports_filed"],
  listening: ["listeners", "listening_minutes", "plays", "play_completion", "play_skip_rate", "play_lighter_visuals", "session_length"],
  pipeline: ["reports_imported", "reports_matched", "stories_judged", "stories_accepted", "scripts_started", "scripts_passed", "recorded_publications", "segments_published", "plays", "completions", "publication_played", "publication_completed", "time_to_publish", "time_to_first_play"],
  cost: ["spend_usd", "provider_attempts", "cost_per_listened_hour", "cost_per_prepared_story", "recorded_publications", "publication_unheard", "operations_rejected"],
  feedback: ["listeners", "ratings", "rating_helpful", "rating_participation", "listener_reports_filed", "reports_filed"],
};
const breakdowns: Record<InsightsView, [string, string][]> = {
  overview: [],
  listening: [["listening_by_local_time", "local_band"], ["session_length", "length_band"], ["listening_coverage", "band"], ["plays", "format"], ["play_completion", "format"], ["play_skip_rate", "format"], ["plays", "player_style"], ["play_lighter_visuals", "player_style"], ["plays", "client"], ["plays", "control"]],
  pipeline: [["reports_imported", "source"], ["reports_matched", "source"], ["segments_published", "source"], ["recorded_publications", "source"], ["publication_played", "source"], ["publication_completed", "source"], ["stories_judged", "station"], ["stories_accepted", "station"], ["scripts_started", "station"], ["scripts_passed", "station"], ["recorded_publications", "station"], ["segments_published", "station"], ["plays", "station"], ["completions", "station"], ["publication_played", "station"], ["publication_completed", "station"]],
  cost: [["spend_usd", "stage"], ["spend_usd", "model"], ["spend_usd", "station"], ["cost_per_listened_hour", "station"]],
  feedback: [["ratings", "rating"], ["rating_helpful", "station"], ["rating_helpful", "format"], ["rating_participation", "station"], ["rating_participation", "format"], ["ratings", "reason"], ["ratings", "station_reason"], ["ratings", "format_reason"], ["listener_reports_filed", "kind"]],
};
export type InsightsData = {
  metrics: Record<string, InsightMetric>;
  breakdowns: Record<string, InsightBreakdown[]>;
  previous: Record<string, InsightMetric>;
  annotations: InsightAnnotation[];
  annotationsUnknown: boolean;
  failed: string[];
};
const empty = (): InsightsData => ({ metrics: {}, breakdowns: {}, previous: {}, annotations: [], annotationsUnknown: false, failed: [] });

export function useInsightCatalog(retry: number) {
  const [state, setState] = useState<{ definitions: InsightDefinition[]; loading: boolean; error: boolean }>({ definitions: [], loading: true, error: false });
  useEffect(() => {
    const controller = new AbortController(); setState({ definitions: [], loading: true, error: false });
    void insightsAPI.catalog(controller.signal).then(definitions => { if (!controller.signal.aborted) setState({ definitions, loading: false, error: false }); }).catch(() => { if (!controller.signal.aborted) setState({ definitions: [], loading: false, error: true }); });
    return () => controller.abort();
  }, [retry]);
  return state;
}

export function useInsights(view: InsightsView, window: InsightWindow, definitions: InsightDefinition[], retry: number) {
  const [state, setState] = useState<{ data: InsightsData; loading: boolean }>({ data: empty(), loading: true });
  const key = JSON.stringify(window);
  useEffect(() => {
    const controller = new AbortController(), data = empty();
    setState({ data, loading: true });
    if (!definitions.length) { setState({ data, loading: false }); return () => controller.abort(); }
    const known = new Map(definitions.map(d => [d.id, d]));
    const ids = metricIDs[view].filter(id => known.has(id));
    const tasks: (() => Promise<void>)[] = [];
    // One group query shares authorization and time basis within the server.
    if (ids.length) tasks.push(async () => { try { const metrics = await insightsAPI.metrics(window, ids, controller.signal); metrics.forEach(metric => { data.metrics[metric.id] = metric; }); } catch { data.failed.push("metrics"); } });
    tasks.push(async () => { try { data.annotations = (await insightsAPI.annotations(window, controller.signal)).annotations || []; } catch { data.annotationsUnknown = true; } });
    if (view === "overview" || view === "listening") {
      if (window.compare) tasks.push(async () => {
        const from = Date.parse(window.from), duration = Date.parse(window.to) - from;
        try { const previous = await insightsAPI.metrics({ ...window, from: new Date(from - duration).toISOString(), to: window.from, compare: false }, ["listening_minutes", "listeners"].filter(id => known.has(id)), controller.signal); previous.forEach(metric => { data.previous[metric.id] = metric; }); } catch { data.failed.push("previous daily values"); }
      });
    }
    breakdowns[view].filter(([id, by]) => known.get(id)?.breakdowns.includes(by)).forEach(([id, by]) => tasks.push(async () => {
      const group = `${id}:${by}`;
      try { data.breakdowns[group] = await insightsAPI.breakdown(window, id, by, controller.signal); }
      catch { data.failed.push(group); }
    }));
    let next = 0;
    const worker = async () => { while (!controller.signal.aborted && next < tasks.length) await tasks[next++](); };
    void Promise.all(Array.from({ length: Math.min(INSIGHT_READ_CONCURRENCY, tasks.length) }, worker)).then(() => { if (!controller.signal.aborted) setState({ data, loading: false }); });
    return () => controller.abort();
    // The primitive key prevents new object identities from restarting requests.
  }, [view, key, definitions, retry]); // eslint-disable-line react-hooks/exhaustive-deps
  return state;
}
