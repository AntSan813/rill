import { createRoot } from "react-dom/client";
import { useStationListening } from "../../src/hooks/use-station-listening";
import type { Entry } from "../../src/lib/api";
import type { StationPreparationWindow } from "../../src/lib/finite-api";
import { discoverSession } from "../../src/lib/session";

declare global {
  interface Window {
    coverageListening: ReturnType<typeof useStationListening>;
    coverageCompletions: string[];
    coverageActive: Entry;
    coverageWindow: StationPreparationWindow;
  }
}

function CoverageListening() {
  const listening = useStationListening("ai-tech", true, () => window.coverageCompletions || []);
  window.coverageListening = listening;
  return <output>{listening.error}</output>;
}

await discoverSession();
createRoot(document.getElementById("root")!).render(<CoverageListening />);
