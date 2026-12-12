import { useState } from "react";
import { createRoot } from "react-dom/client";
import { Queue } from "../../src/components/studio";
import type { Entry } from "../../src/lib/api";
import "../../src/index.css";
import "../../src/studio.css";

export type QueueFixture = { entries: Entry[]; activeIndex: number; stationID: string; arrivalsLoaded?: boolean };
export type QueueWindow = Window & { setArrivalQueue: (value: QueueFixture) => void; arrivalQueue: QueueFixture };

function Fixture() {
  const target = window as QueueWindow;
  const [queue, setQueue] = useState(target.arrivalQueue);
  target.setArrivalQueue = setQueue;
  return <main style={{ height: "100dvh", display: "flex", maxWidth: 360 }}><Queue {...queue} played={[]} startIndex={0} playing={false} onPlay={() => {}} onReplay={() => {}} onSources={() => {}} onLibrary={() => {}} /></main>;
}

createRoot(document.getElementById("root")!).render(<Fixture />);
