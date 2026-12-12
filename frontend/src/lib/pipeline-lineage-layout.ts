import type { LineageEdge, LineageKind, LineageNode } from "./pipeline-lineage";

export const lineageID = (node: Pick<LineageNode, "id" | "kind">) => `${node.kind}:${node.id}`;

/** Separate walks avoid highlighting siblings reached by walking back out of an ancestor. */
export function lineageNeighborhood(id: string, edges: LineageEdge[]): Set<string> {
  const connected = new Set([id]);
  for (const direction of ["up", "down"]) {
    const adjacency = new Map<string, string[]>();
    for (const edge of edges) {
      const from = direction === "up" ? edge.to : edge.from, to = direction === "up" ? edge.from : edge.to;
      adjacency.set(from, [...(adjacency.get(from) || []), to]);
    }
    const seen = new Set([id]), queue = [id];
    for (let cursor = 0; cursor < queue.length; cursor++) for (const next of adjacency.get(queue[cursor]) || []) {
      if (!seen.has(next)) { seen.add(next); connected.add(next); queue.push(next); }
    }
  }
  return connected;
}

/** Fixed columns and a separate ignored lane keep layouts stable across renders. */
export function lineagePositions(nodes: LineageNode[]) {
  const columns: Record<LineageKind, number> = { source: 0, article: 1, story: 2, segment: 3, station: 4 };
  const lanes = new Map<string, LineageNode[]>();
  for (const node of nodes) {
    const lane = node.status === "ignored" && node.kind === "story" ? "ignored" : node.kind;
    lanes.set(lane, [...(lanes.get(lane) || []), node]);
  }
  const storyRows = lanes.get("story")?.length || 0;
  const positions = new Map<string, { x: number; y: number }>();
  for (const [lane, items] of lanes) {
    items.sort((a, b) => (a.at || "").localeCompare(b.at || "") || a.label.localeCompare(b.label) || a.id.localeCompare(b.id));
    items.forEach((node, index) => positions.set(lineageID(node), { x: columns[node.kind] * 292, y: 68 + index * 94 + (lane === "ignored" ? storyRows * 94 + 88 : 0) }));
  }
  return positions;
}
