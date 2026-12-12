import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./index.css";
import "./studio.css";
import "./shell.css";
import "./components/auth.css";
import "./components/creator.css";
import { AuthGate } from "./components/auth-gate";
import { installClientErrors } from "@/lib/client-errors";

installClientErrors();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <AuthGate />
  </StrictMode>,
);
