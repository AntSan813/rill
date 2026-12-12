import { ListenerReporterProvider } from "../../src/components/listener-reporter";
import { useState } from "react";
import { createRoot } from "react-dom/client";
import { discoverSession } from "../../src/lib/session";
import { SegmentFeedback } from "../../src/components/segment-feedback";
import { OwnerInsights } from "../../src/components/owner-insights";
import { ProductionControls } from "../../src/components/production-controls";
import { FeedbackAdmin } from "../../src/components/feedback-admin";
import "../../src/index.css";
import "../../src/studio.css";

type FixtureWindow = Window & { feedbackFixtureDark?: boolean; advanceFeedbackSelection?: () => void };
const fixtureWindow = window as FixtureWindow;

function Fixture() {
  const [selection, setSelection] = useState({ stationId: "fixture-station", segmentId: "first-segment", title: "Fictional first publication" });
  fixtureWindow.advanceFeedbackSelection = () => setSelection({ stationId: "other-fixture-station", segmentId: "second-segment", title: "Fictional next publication" });
  return <main className="feedback-fixture" style={{ height: "100dvh", overflow: "auto", width: "100%", maxWidth: "1020px", margin: "auto", padding: "24px" }}>
    <p style={{ fontSize: "12px", marginBottom: "12px" }}>Fictional local fixture · no media or provider requests</p>
    <SegmentFeedback {...selection} />
    <OwnerInsights stationId="fixture-station" />
    <ProductionControls />
    <FeedbackAdmin />
  </main>;
}

await discoverSession();
document.documentElement.classList.toggle("dark", !!fixtureWindow.feedbackFixtureDark);
document.documentElement.classList.toggle("light", !fixtureWindow.feedbackFixtureDark);
createRoot(document.getElementById("root")!).render(<ListenerReporterProvider><Fixture /></ListenerReporterProvider>);
