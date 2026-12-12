import {
  ArrowsLeftRight,
  Brain,
  ChartBar,
  Database,
  DownloadSimple,
  ListNumbers,
  MagnifyingGlass,
  Newspaper,
  Rss,
  Stack,
  Tag,
  Waveform,
} from "@phosphor-icons/react";

const symbols = {
  data: Database,
  source: Rss,
  topic: Tag,
  fetch: DownloadSimple,
  report: Newspaper,
  story: Stack,
  segment: Waveform,
  edition: ListNumbers,
  ranking: ChartBar,
  context: Brain,
  handoff: ArrowsLeftRight,
};

export type InspectKind = keyof typeof symbols;

// A shared inspection badge, with a different entity symbol for each target.
// The button/summary owns the accessible name; the mark is decorative.
export function AdminInspect({kind,label}:{kind:InspectKind;label?:string}) {
  const Symbol = symbols[kind];
  return <span className="admin-inspect" data-inspect-kind={kind} title={`Inspect ${label || kind}`} aria-hidden="true">
    <Symbol className="admin-inspect-entity"/>
    <MagnifyingGlass className="admin-inspect-lens" weight="bold"/>
  </span>;
}
