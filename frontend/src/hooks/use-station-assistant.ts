import { useEffect, useRef, useState } from "react";
import { ApiError, api, type Channel } from "@/lib/api";
import { accountAuthority, isCurrentAccount } from "@/lib/session";
import { stationAssistantAPI, type SetupRequest, type SetupProposal, type SetupSuggestion } from "@/lib/station-assistant-api";
const message = (error: unknown) => error instanceof Error ? error.message : "Please try again.";
export function useStationAssistant(station: Channel, onSaved: (value: Channel) => void) {
 const generation = useRef(accountAuthority().generation).current;
 const session = accountAuthority().session;
 const key = `rill.station-setup.${session.mode === "invited" ? session.principal.account_id : "local"}.${station.id}`;
 const pending = useRef<AbortController | null>(null), attempt = useRef<SetupRequest | null>(null);
 const [job, setJob] = useState<SetupSuggestion | null>(null), [proposal, setProposal] = useState<SetupProposal | null>(null), [prompt, setPrompt] = useState(station.description);
 const [busy, setBusy] = useState(false), [loading, setLoading] = useState(true), [error, setError] = useState(""), [uncertain, setUncertain] = useState(false), [conflict, setConflict] = useState(false), [applied, setApplied] = useState(false), [monitor, setMonitor] = useState(true);
 const current = (control: AbortController) => !control.signal.aborted && isCurrentAccount(generation);
 const remember = (value: SetupRequest | null) => { attempt.current = value; try { if (value) sessionStorage.setItem(key, JSON.stringify(value)); else sessionStorage.removeItem(key); } catch { /* Exact in-memory retries remain available. */ } };
 const adopt = (value: SetupSuggestion) => { setJob(value); setMonitor(true); setPrompt(value.prompt); setUncertain(false); remember(null); if (value.proposal) setProposal(structuredClone(value.proposal)); };
 useEffect(() => {
  const control = new AbortController(); pending.current = control;
  try { const raw = sessionStorage.getItem(key); if (raw) { attempt.current = JSON.parse(raw); setPrompt(attempt.current!.prompt); setUncertain(true); } } catch { /* Storage is optional. */ }
  void stationAssistantAPI.list(station.id, control.signal).then(values => {
   if (!current(control)) return;
   const saved = attempt.current ? values.find(value => value.request_id === attempt.current!.request_id) : values[0]; if (saved) adopt(saved);
  }).catch(error => { if (current(control)) setError(message(error)); }).finally(() => { if (current(control)) setLoading(false); });
  return () => control.abort();
 }, [station.id]);
 useEffect(() => {
  if (job?.status !== "running" || !monitor) return;
  const control = new AbortController(); let timer: ReturnType<typeof setTimeout>;
  const check = async () => { try { const value = await stationAssistantAPI.get(station.id, job.id, control.signal); if (!current(control)) return; if (value.status === "running") timer = setTimeout(check, 1200); else adopt(value); } catch (error) { if (current(control)) { setError(message(error)); setMonitor(false); } } };
  timer = setTimeout(check, 1200); return () => { control.abort(); clearTimeout(timer); };
 }, [station.id, job?.id, job?.status, monitor]);
 useEffect(() => () => pending.current?.abort(), []);
 const generate = async () => {
  if (busy || loading || job?.status === "running") return;
  if (!attempt.current) remember({ request_id: crypto.randomUUID(), settings_version: station.settings_version || 1, prompt });
  const control = new AbortController(); pending.current = control; setBusy(true); setError(""); setApplied(false); setJob(null); setProposal(null);
  try { const value = await stationAssistantAPI.start(station.id, attempt.current!, control.signal); if (current(control)) adopt(value); }
  catch (error) { if (current(control)) { const unknown = !(error instanceof ApiError) || error.status >= 500 && error.code !== "generation_unavailable"; setUncertain(unknown); if (!unknown) remember(null); setConflict(error instanceof ApiError && error.status === 409 && (error.code === "settings_changed" || error.code === "setup_request_changed")); setError(unknown ? "The response was not received. Retry the same request to check it without starting another." : message(error)); } }
  finally { if (current(control)) setBusy(false); }
 };
 const apply = async () => {
  if (!job || !proposal || busy) return;
  const control = new AbortController(); pending.current = control; setBusy(true); setError("");
  try { const value = await stationAssistantAPI.apply(station.id, job.id, job.settings_version, proposal, control.signal); if (current(control)) { setApplied(true); onSaved(value); } }
  catch (error) { if (current(control)) { setConflict(error instanceof ApiError && error.status === 409); setError(message(error)); } }
  finally { if (current(control)) setBusy(false); }
 };
 const reload = async () => {
  const control = new AbortController(); pending.current = control; setBusy(true); setError("");
  try { const value = await api.channel(station.id, control.signal); if (current(control)) { onSaved(value); setConflict(false); setJob(null); setProposal(null); setApplied(false); } }
  catch (error) { if (current(control)) setError(message(error)); } finally { if (current(control)) setBusy(false); }
 };
 const checkProgress = () => { setError(""); setMonitor(true); };
 return { monitor, checkProgress, job, proposal, setProposal, prompt, setPrompt, busy, loading, error, uncertain, conflict, applied, generate, apply, reload };
}
