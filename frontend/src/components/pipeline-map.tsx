import { ReportProblemButton } from "@/components/listener-reporter";
import { memo, useCallback, useEffect, useMemo, useState } from "react";
import { Article, ArrowLeft, Broadcast, CaretRight, Microphone, Rss, Stack, TreeStructure } from "@phosphor-icons/react";
import { Background, Controls, Handle, MiniMap, Position, ReactFlow, type Edge, type Node, type NodeProps } from "@xyflow/react";
import { useTheme } from "@/lib/theme";
import { useShell } from "@/shell-context";
import { SectionHeading } from "@/components/page-header";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { PipelineNodeSheet, type DetailTarget } from "@/components/pipeline-node-details";
import { lineageAPI, type LineageGraph, type LineageKind, type LineageNode, type LineageQuery } from "@/lib/pipeline-lineage";
import { lineageID, lineageNeighborhood, lineagePositions } from "@/lib/pipeline-lineage-layout";
import type { SourceConfig } from "@/lib/models";
import "@xyflow/react/dist/style.css";
import "./pipeline-map.css";

const icons = { source: Rss, article: Article, story: Stack, segment: Microphone, station: Broadcast };
const labels: Record<LineageKind, string> = { source: "Source", article: "Article", story: "Story", segment: "Segment", station: "Station" };
const statusLabel = (status: string) => ({ aired: "Published", waiting: "Waiting", ignored: "Ignored", written: "Written", grouped: "Grouped", pulled: "Received", active: "Active", disabled: "Paused" })[status] || "";
type GraphNode = Node<{ record: LineageNode; connected?: boolean; focus: (id: string | null) => void; inspect: (record: LineageNode) => void }, "lineage">;
const LineageCard = memo(function LineageCard({ data }: NodeProps<GraphNode>) {
  const { record, connected, focus } = data, Icon = record.collapsed ? TreeStructure : icons[record.kind];
  return <>
    <Handle type="target" position={Position.Left} isConnectable={false} />
    <button type="button" className="lineage-node nodrag nopan" data-kind={record.kind} data-entity-id={record.id} data-status={record.status} data-connected={connected} data-collapsed={record.collapsed || undefined} title={record.reason || record.label} aria-disabled={record.collapsed && !record.expand || undefined} onClick={() => data.inspect(record)} aria-label={`${labels[record.kind]}: ${record.label}`} onFocus={() => focus(lineageID(record))} onBlur={() => focus(null)}>
      <span className="lineage-node-type"><Icon aria-hidden="true" /><span>{record.collapsed ? `${record.counts.total || 0} items` : labels[record.kind]}</span>{statusLabel(record.status) && <small>{statusLabel(record.status)}</small>}</span>
      <span className="lineage-node-label">{record.label}{record.collapsed && <CaretRight aria-hidden="true" />}</span>
    </button>
    <Handle type="source" position={Position.Right} isConnectable={false} />
  </>;
});
const LaneHeading = memo(function LaneHeading({ data }: NodeProps<Node<{ label: string; count: number }>>) { return <div className="lineage-lane"><strong>{data.label}</strong><span>{data.count}</span></div>; });
const nodeTypes = { lineage: LineageCard, lane: LaneHeading };
const columns: LineageKind[] = ["source", "article", "story", "segment", "station"];
const day = () => new Date().toISOString().slice(0, 10);
type Filters = { range: string; station: string; source: string; status: string; from: string; to: string };

function Filter({ label, value, onChange, options }: { label: string; value: string; onChange: (value: string) => void; options: { id: string; label: string }[] }) {
  return <label className="lineage-filter"><span>{label}</span><Select value={value} onValueChange={onChange}><SelectTrigger aria-label={label}><SelectValue /></SelectTrigger><SelectContent>{options.map(option => <SelectItem key={option.id} value={option.id}>{option.label}</SelectItem>)}</SelectContent></Select></label>;
}

export default function PipelineMap({ sources }: { sources: SourceConfig[] }) {
  const { channels } = useShell();
  const theme = useTheme();
  const [narrow, setNarrow] = useState(() => matchMedia("(max-width: 760px)").matches);
  useEffect(() => {
    const viewport = matchMedia("(max-width: 760px)");
    const update = () => setNarrow(viewport.matches);
    viewport.addEventListener("change", update);
    return () => viewport.removeEventListener("change", update);
  }, []);
  const [filters, setFilters] = useState<Filters>({ range: "24h", station: "all", source: "all", status: "all", from: day(), to: day() });
  const [expanded, setExpanded] = useState<LineageQuery | null>(null), [history, setHistory] = useState<LineageQuery[]>([]);
  const [graph, setGraph] = useState<LineageGraph | null>(null), [failed, setFailed] = useState(false), [retry, setRetry] = useState(0);
  const [hovered, setHovered] = useState<string | null>(null), [target, setTarget] = useState<DetailTarget | null>(null);
  const validRange = filters.range !== "custom" || !!filters.from && !!filters.to && filters.from <= filters.to;
  const query = useMemo<LineageQuery>(() => {
    if (expanded) return expanded;
    const to = filters.range === "custom" ? Date.parse(`${filters.to}T00:00:00Z`) + 86_400_000 : Date.now();
    const from = filters.range === "custom" ? Date.parse(`${filters.from}T00:00:00Z`) : to - (filters.range === "7d" ? 7 : 1) * 86_400_000;
    return { ...(Number.isFinite(from) && Number.isFinite(to) ? { from: new Date(from).toISOString(), to: new Date(to).toISOString() } : {}), station_id: filters.station === "all" ? undefined : filters.station, source_id: filters.source === "all" ? undefined : filters.source, status: filters.status === "all" ? undefined : filters.status };
  }, [filters, expanded]);
  useEffect(() => {
    setGraph(null); setFailed(false); setHovered(null);
    if (!validRange) return;
    const controller = new AbortController();
    void lineageAPI.graph(query, controller.signal).then(value => { if (!controller.signal.aborted) setGraph(value); }).catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => controller.abort();
  }, [query, validRange, retry]);
  const change = (key: keyof Filters, value: string) => { setFilters(previous => ({ ...previous, [key]: value })); setExpanded(null); setHistory([]); setTarget(null); };
  const positions = useMemo(() => lineagePositions(graph?.nodes || []), [graph]);
  const neighborhood = useMemo(() => hovered ? lineageNeighborhood(hovered, graph?.edges || []) : null, [hovered, graph]);
  const inspect = useCallback((record: LineageNode) => {
    if (record.collapsed && record.expand) { setHistory(previous => [...previous, query]); setExpanded(record.expand); }
    else if (!record.collapsed) setTarget({ kind: record.kind, id: record.id, label: record.label });
  }, [query]);
  // Hover replaces node data; fixed dimensions prevent a hidden measurement pass during a pointer click.
  const nodes = useMemo<Node[]>(() => {
    if (!graph) return [];
    const headings: Node[] = columns.map((kind, index) => ({ id: `lane:${kind}`, type: "lane", position: { x: index * 292, y: 0 }, data: { label: kind === "story" ? "Stories" : `${labels[kind]}s`, count: graph.nodes.filter(node => node.kind === kind && !(kind === "story" && node.status === "ignored")).reduce((total, node) => total + (node.collapsed ? node.counts.total || 1 : 1), 0) }, width: 236, height: 44, selectable: false, draggable: false, focusable: false }));
    const ignored = graph.nodes.filter(node => node.kind === "story" && node.status === "ignored");
    if (ignored.length) headings.push({ id: "lane:ignored", type: "lane", position: { x: 584, y: Math.min(...ignored.map(node => positions.get(lineageID(node))!.y)) - 54 }, data: { label: "Ignored", count: ignored.reduce((sum, node) => sum + (node.collapsed ? node.counts.total || 1 : 1), 0) }, width: 236, height: 44, selectable: false, draggable: false, focusable: false });
    return [...headings, ...graph.nodes.map(record => ({ id: lineageID(record), type: "lineage", position: positions.get(lineageID(record))!, data: { record, connected: neighborhood ? neighborhood.has(lineageID(record)) : undefined, focus: setHovered, inspect }, width: 236, height: 78, sourcePosition: Position.Right, targetPosition: Position.Left, draggable: false, focusable: false }))];
  }, [graph, positions, neighborhood, inspect]);
  const edges = useMemo<Edge[]>(() => (graph?.edges || []).map((edge, index) => ({ id: `${edge.from}:${edge.to}:${edge.kind}:${index}`, source: edge.from, target: edge.to, type: "default", className: neighborhood ? neighborhood.has(edge.from) && neighborhood.has(edge.to) ? "lineage-edge-active" : "lineage-edge-dim" : undefined, ariaLabel: ({ pulled: "Article received", grouped: "Grouped into story", ignored: "Ignored", written: "Segment written", aired: "Published on station" })[edge.kind], data: { kind: edge.kind } })), [graph, neighborhood]);
  const initialFit = useMemo(() => ({ padding: .18, minZoom: .25, maxZoom: .9, nodes: [...columns.map(kind => ({ id: `lane:${kind}` })), ...(graph?.nodes || []).filter(node => positions.get(lineageID(node))!.y < 500).map(node => ({ id: lineageID(node) }))] }), [graph, positions]);

  return <section className="pipeline-map-view" aria-label="Pipeline map">
    <SectionHeading title="From source to station" description="Follow the reporting, writing and publication of each story." />
    <div className="lineage-filters" role="group" aria-label="Map filters">
      <Filter label="Date range" value={filters.range} onChange={value => change("range", value)} options={[{ id: "24h", label: "Last 24 hours" }, { id: "7d", label: "Last 7 days" }, { id: "custom", label: "Custom" }]} />
      <Filter label="Station" value={filters.station} onChange={value => change("station", value)} options={[{ id: "all", label: "All stations" }, ...channels.map(station => ({ id: station.id, label: station.name }))]} />
      <Filter label="Source" value={filters.source} onChange={value => change("source", value)} options={[{ id: "all", label: "All sources" }, ...sources.map(source => ({ id: source.id, label: source.name }))]} />
      <Filter label="Status" value={filters.status} onChange={value => change("status", value)} options={[{ id: "all", label: "All stories" }, { id: "aired", label: "Aired" }, { id: "waiting", label: "Waiting" }, { id: "ignored", label: "Ignored" }]} />
      {filters.range === "custom" && <><label className="lineage-filter"><span>From</span><Input type="date" aria-label="From" value={filters.from} max={filters.to} onChange={event => change("from", event.target.value)} /></label><label className="lineage-filter"><span>To</span><Input type="date" aria-label="To" value={filters.to} min={filters.from} onChange={event => change("to", event.target.value)} /></label></>}
    </div>
    {history.length > 0 && <div className="lineage-drilldown"><Button variant="ghost" size="sm" onClick={() => { setExpanded(history.at(-1)!); setHistory(previous => previous.slice(0, -1)); }}><ArrowLeft />Back to overview</Button><span>Showing a smaller group</span></div>}
    {!validRange ? <p role="alert" className="page-empty">Choose a start date on or before the end date.<ReportProblemButton fromError /></p> : failed ? <div className="lineage-empty" role="alert"><TreeStructure /><p>The map could not be loaded.</p><Button variant="outline" onClick={() => setRetry(value => value + 1)}>Try again</Button><ReportProblemButton fromError /></div> : !graph ? <p className="lineage-loading" role="status"><Loader />Loading the map…</p> : !graph.nodes.length ? <div className="lineage-empty"><TreeStructure /><h3>No activity in this view</h3><p>Try a longer date range or fewer filters.</p></div> : <>
      <div className="pipeline-map" aria-label="Story lineage canvas" data-node-count={graph.nodes.length}>
        <ReactFlow key={`${JSON.stringify(query)}:${narrow}`} colorMode={theme} nodes={nodes} edges={edges} nodeTypes={nodeTypes} nodesDraggable={false} nodesConnectable={false} nodesFocusable={false} edgesFocusable={false} elementsSelectable={false} minZoom={.02} maxZoom={1.8} defaultViewport={{ x: 12, y: 24, zoom: .78 }} fitView={!narrow} fitViewOptions={initialFit} onNodeMouseEnter={(_, node) => { if (node.type === "lineage") setHovered(node.id); }} onNodeMouseLeave={() => setHovered(null)} onlyRenderVisibleElements={false} aria-label="Source to station lineage">
          <Background gap={24} size={1} />
          <Controls showInteractive={false} fitViewOptions={{ padding: .15, minZoom: .02, maxZoom: 1 }} />
          <MiniMap className="lineage-minimap" pannable zoomable nodeColor="var(--surface-raised)" maskColor="var(--lineage-minimap-mask)" ariaLabel="Map overview" />
        </ReactFlow>
      </div>
      <div className="lineage-map-caption"><p>{graph.nodes.some(node => node.collapsed && !node.expand) ? "Choose a source or station to inspect grouped connections." : "Hover to follow a lineage. Select an item for details."}</p><p>{graph.nodes.length} items{graph.collapsed_count > 0 ? ` · ${graph.collapsed_count} in groups` : ""}</p></div>
    </>}
    <PipelineNodeSheet key={target ? `${target.kind}:${target.id}` : "closed"} target={target} onClose={() => setTarget(null)} />
  </section>;
}
