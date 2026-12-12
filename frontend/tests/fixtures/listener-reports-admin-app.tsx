import { createRoot } from "react-dom/client";
import { discoverSession } from "../../src/lib/session";
import { FeedbackAdmin } from "../../src/components/feedback-admin";
import "../../src/index.css";
import "../../src/studio.css";

await discoverSession();
createRoot(document.getElementById("root")!).render(<main style={{ height: "100dvh", overflow: "auto", padding: 24 }}><FeedbackAdmin /></main>);
