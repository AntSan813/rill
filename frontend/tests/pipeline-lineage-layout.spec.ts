import { expect, test } from "@playwright/test";
import { lineageID, lineageNeighborhood, lineagePositions } from "../src/lib/pipeline-lineage-layout";
import type { LineageEdge, LineageNode } from "../src/lib/pipeline-lineage";

const node = (kind: LineageNode["kind"], id: string, status = "waiting"): LineageNode => ({ kind, id, status, label: id, counts: {} });
const edges: LineageEdge[] = [
  { from: "source:one", to: "article:one", kind: "pulled" },
  { from: "source:one", to: "article:sibling", kind: "pulled" },
  { from: "article:one", to: "story:one", kind: "grouped" },
  { from: "article:two", to: "story:one", kind: "grouped" },
  { from: "story:one", to: "segment:one", kind: "written" },
  { from: "segment:one", to: "station:one", kind: "aired" },
  { from: "segment:one", to: "station:two", kind: "aired" },
];

test("lineage walks both ways without pulling sibling branches through shared ancestors", () => {
  expect([...lineageNeighborhood("article:one", edges)].sort()).toEqual(["article:one", "segment:one", "source:one", "station:one", "station:two", "story:one"].sort());
  expect([...lineageNeighborhood("story:one", edges)].sort()).toEqual(["article:one", "article:two", "segment:one", "source:one", "station:one", "station:two", "story:one"].sort());
});

test("shared identifiers remain distinct, and column positions do not depend on response ordering", () => {
  const nodes = [node("source", "one"), node("article", "one"), node("story", "one"), node("segment", "one"), node("station", "one")];
  const positions = lineagePositions(nodes);
  expect(positions.size).toBe(5);
  expect(nodes.map(value => positions.get(lineageID(value))?.x)).toEqual([0, 292, 584, 876, 1168]);
  expect([...lineagePositions([...nodes].reverse())].sort()).toEqual([...positions].sort());
});

test("ignored stories sit below stories while a 500-node lane remains deterministic", () => {
  const nodes = Array.from({ length: 498 }, (_, index) => node("article", `article-${String(index).padStart(3, "0")}`));
  nodes.push(node("story", "active"), node("story", "ignored", "ignored"));
  const positions = lineagePositions(nodes);
  expect(positions.size).toBe(500);
  expect(positions.get("story:ignored")!.y).toBeGreaterThan(positions.get("story:active")!.y + 94);
  expect(new Set(nodes.filter(value => value.kind === "article").map(value => positions.get(lineageID(value))!.y)).size).toBe(498);
  expect([...lineagePositions([...nodes].reverse())].sort()).toEqual([...positions].sort());
});
