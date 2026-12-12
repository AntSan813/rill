import { createRoot } from "react-dom/client";
import { discoverSession } from "../../src/lib/session";
import { AdvertisingSettings } from "../../src/components/advertising-settings";
import "../../src/index.css";
import "../../src/studio.css";

// This isolated editor harness exercises validation and conflict handling.
await discoverSession();
createRoot(document.getElementById("root")!).render(<main style={{ height: "100dvh", overflow: "auto", width: "100%", maxWidth: "1020px", margin: "auto", padding: "24px" }}><AdvertisingSettings /></main>);
