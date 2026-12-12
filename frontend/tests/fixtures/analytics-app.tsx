import { useState } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { discoverSession } from "../../src/lib/session";
import { OwnerInsights } from "../../src/components/owner-insights";
import { AdminInsights } from "../../src/components/admin-insights";
import "../../src/index.css";
import "../../src/studio.css";

type FixtureWindow = Window & { analyticsFixtureDark?: boolean; analyticsFixturePanel?: "owner" | "system" };
const fixtureWindow = window as FixtureWindow;
function Fixture() {
  const [panel, setPanel] = useState(fixtureWindow.analyticsFixturePanel || "owner");
  return <main className="feedback-fixture" style={{ height: "100dvh", overflow: "auto", width: "100%", maxWidth: "1020px", margin: "auto", padding: "24px" }}>
    <p style={{ fontSize: "12px", marginBottom: "12px" }}>Fictional analytics fixture · no media or provider requests</p>
    <div className="analytics-reference-links"><button onClick={() => setPanel("owner")}>Owner fixture</button><button onClick={() => setPanel("system")}>System fixture</button></div>
    {panel === "owner" ? <OwnerInsights stationId="fixture-station" /> : <AdminInsights />}
  </main>;
}
await discoverSession();
document.documentElement.classList.toggle("dark", !!fixtureWindow.analyticsFixtureDark);
document.documentElement.classList.toggle("light", !fixtureWindow.analyticsFixtureDark);
createRoot(document.getElementById("root")!).render(<MemoryRouter initialEntries={["/admin/insights"]}><Fixture /></MemoryRouter>);
