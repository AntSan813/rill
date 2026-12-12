import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Check, Copy, Key, Plus, Trash } from "@phosphor-icons/react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions } from "@/components/station-form-actions";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { creatorAPI } from "@/lib/creator-api";
import { creatorPipelineAPI } from "@/lib/creator-pipeline-api";
import { hasCapability } from "@/lib/access";
import { ApiError } from "@/lib/http";
import { requestID } from "@/lib/request-id";
import { accountAuthority, activeSession, authSnapshot, isCurrentAccount, subscribeAuth } from "@/lib/session";
import type { Channel, CreatorToken, Publication, StationProgramming, StationProgrammingRequest } from "@/lib/models";
import "@/components/creator-pipeline.css";

const message = (error: unknown) => error instanceof Error ? error.message : "The request could not be completed.";
const hasDate = (value?: string) => !!value && !value.startsWith("0001-");
const expiry = (value: string) => new Date(value).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
const tokenState = (value: CreatorToken) => value.status ? { active: "Active", expired: "Expired", revoked: "Revoked", invalidated: "Invalidated" }[value.status] : hasDate(value.revoked_at) ? "Revoked" : Date.parse(value.expires_at) <= Date.now() ? "Expired" : "Active";
function eligiblePublication(value: Publication, station: Channel) {
  const at = Date.parse(value.first_eligible_at), age = Date.now() - at;
  return !hasDate(value.withdrawn_at) && !hasDate(value.superseded_at) && Number.isFinite(age) && age >= 0 && age <= (station.curation?.max_age_hours || 168) * 3_600_000 && (station.source_mode !== "original_only" || value.origin === "creator");
}

export function CreatorPipeline({ station, onClose }: { station: Channel; onClose: () => void }) {
  const authority = useRef(accountAuthority()).current;
  const pendingTokens = useRef<AbortController | null>(null), pendingProgram = useRef<AbortController | null>(null);
  const [tokens, setTokens] = useState<CreatorToken[]>([]), [tokensLoading, setTokensLoading] = useState(authority.session.mode === "invited"), [tokenBusy, setTokenBusy] = useState(false), [tokenError, setTokenError] = useState("");
  const [name, setName] = useState(""), [days, setDays] = useState("30"), [secret, setSecret] = useState<{ value: string; credential: CreatorToken } | null>(null), [copied, setCopied] = useState(false), [issueUncertain, setIssueUncertain] = useState(false);
  const [allowGeneration, setAllowGeneration] = useState(false);
  const [program, setProgram] = useState<StationProgramming | null>(null), [publications, setPublications] = useState<Publication[]>([]), [programLoading, setProgramLoading] = useState(true), [programBusy, setProgramBusy] = useState(false), [programError, setProgramError] = useState(""), [programConflict, setProgramConflict] = useState(false), [programNotice, setProgramNotice] = useState("");
  const [uncertain, setUncertain] = useState(false);
  const [, setAccountRevision] = useState(0);
  const attempt = useRef<StationProgrammingRequest | null>(null);
  const liveSession = authSnapshot().session;
  const invited = authority.session.mode === "invited", canProgram = isCurrentAccount(authority.generation) && activeSession(liveSession) && hasCapability(liveSession, "publish_scripts");
  const canIssue = isCurrentAccount(authority.generation) && liveSession?.mode === "invited" && liveSession.authenticated && liveSession.access.capabilities.write_scripts;
  const canAllowGeneration = canIssue && liveSession?.mode === "invited" && liveSession.authenticated && liveSession.access.capabilities.new_production;
  const current = (controller: AbortController) => !controller.signal.aborted && isCurrentAccount(authority.generation);
  useEffect(() => {
    const clear = () => { pendingTokens.current?.abort(); pendingProgram.current?.abort(); setSecret(null); attempt.current = null; };
    const unsubscribe = subscribeAuth(() => { if (!isCurrentAccount(authority.generation)) clear(); else { const session = authSnapshot().session; if (session?.mode !== "invited" || !session.authenticated || !session.access.capabilities.new_production) setAllowGeneration(false); setAccountRevision(value => value + 1); } });
    return () => { unsubscribe(); pendingTokens.current?.abort(); pendingProgram.current?.abort(); attempt.current = null; };
  }, [authority.generation]);
  const loadTokens = async () => {
    if (!invited) return;
    pendingTokens.current?.abort(); const controller = new AbortController(); pendingTokens.current = controller;
    setTokensLoading(true); setTokenError(""); setSecret(null); setCopied(false);
    try {
      const value = await creatorPipelineAPI.tokens(station.id, controller.signal);
      if (current(controller)) { setTokens(value); setIssueUncertain(false); }
    } catch (error) { if (current(controller)) setTokenError(message(error)); }
    finally { if (current(controller)) setTokensLoading(false); }
  };
  const loadProgram = async () => {
    pendingProgram.current?.abort(); const controller = new AbortController(); pendingProgram.current = controller;
    setProgramLoading(true); setProgramError(""); setProgramNotice("");
    try {
      const [value, publications] = await Promise.all([creatorPipelineAPI.programming(station.id, controller.signal), creatorAPI.publications(station.id, controller.signal)]);
      if (current(controller)) { setProgram(value); setPublications(publications); setProgramConflict(false); }
    } catch (error) { if (current(controller)) setProgramError(message(error)); }
    finally { if (current(controller)) setProgramLoading(false); }
  };
  useEffect(() => { void loadTokens(); void loadProgram(); }, [station.id]);
  const issue = async () => {
    if (!invited || !canIssue || allowGeneration && !canAllowGeneration || tokenBusy || issueUncertain || secret) return;
    const controller = new AbortController(); pendingTokens.current = controller;
    setTokenBusy(true); setTokenError(""); setCopied(false);
    try {
      const value = await creatorPipelineAPI.issue(station.id, name.trim(), Number(days), controller.signal, allowGeneration);
      if (current(controller)) { setTokens(values => [value.credential, ...values]); setSecret({ value: value.token, credential: value.credential }); setName(""); setAllowGeneration(false); }
    } catch (error) {
      if (current(controller)) {
        const uncertain = !(error instanceof ApiError) || error.status >= 500;
        setIssueUncertain(uncertain);
        setTokenError(uncertain ? "The credential response was not received. Reload credentials, revoke any newly issued one, then create another." : message(error));
      }
    } finally { if (current(controller)) setTokenBusy(false); }
  };
  const revoke = async (credential: CreatorToken) => {
    const controller = new AbortController(); pendingTokens.current = controller; setTokenBusy(true); setTokenError("");
    try {
      const value = await creatorPipelineAPI.revoke(station.id, credential, controller.signal);
      if (current(controller)) { setTokens(values => values.map(token => token.id === value.id ? value : token)); if (secret?.credential.id === value.id) setSecret(null); }
    } catch (error) { if (current(controller)) setTokenError(message(error)); }
    finally { if (current(controller)) setTokenBusy(false); }
  };
  const copy = async () => {
    if (!secret || !isCurrentAccount(authority.generation)) return;
    try { await navigator.clipboard.writeText(secret.value); if (isCurrentAccount(authority.generation)) setCopied(true); }
    catch { if (isCurrentAccount(authority.generation)) setTokenError("Copy was unavailable. Select the credential and copy it manually."); }
  };
  const apply = async (value?: Omit<StationProgrammingRequest, "request_id" | "expected_revision">) => {
    if (!canProgram || !program || programBusy || programConflict) return;
    if (!attempt.current && value) attempt.current = { ...value, request_id: requestID(), expected_revision: program.revision };
    if (!attempt.current) return;
    const controller = new AbortController(); pendingProgram.current = controller;
    setProgramBusy(true); setProgramError(""); setProgramNotice("");
    try {
      const receipt = await creatorPipelineAPI.program(station.id, attempt.current, controller.signal);
      if (!current(controller)) return;
      attempt.current = null; setUncertain(false); setProgram(receipt); setProgramNotice("Running order saved.");
      try {
        const latest = await creatorPipelineAPI.programming(station.id, controller.signal);
        if (current(controller)) setProgram(latest);
      } catch (error) { if (current(controller)) setProgramError(`Change saved. Reload to see the latest order. ${message(error)}`); }
    } catch (error) {
      if (current(controller)) {
        if (error instanceof ApiError && error.status < 500) { attempt.current = null; setUncertain(false); setProgramConflict(error.status === 409); setProgramError(error.status === 409 ? "The running order changed in another window. Reload it before making another change." : message(error)); }
        else { setUncertain(true); setProgramError("The result was not received. Retry this change to safely check the same request."); }
      }
    } finally { if (current(controller)) setProgramBusy(false); }
  };
  const included = (program?.entries || []).filter(entry => entry.included).sort((a, b) => a.position - b.position);
  const move = (index: number, direction: number) => {
    const ids = included.map(entry => entry.id), target = index + direction;
    [ids[index], ids[target]] = [ids[target], ids[index]];
    void apply({ action: "reorder", entry_ids: ids });
  };
  const locked = programBusy || programLoading || programConflict || uncertain || !canProgram;
  const available = publications.filter(value => eligiblePublication(value, station) && !included.some(entry => entry.publication_id === value.id));
  return <Dialog open onOpenChange={value => { if (!value) onClose(); }}><DialogContent className="studio-dialog creator-pipeline-dialog" aria-describedby={undefined}><DialogHeader><DialogTitle>Station pipeline</DialogTitle></DialogHeader><div className="creator-dialog-body">
    <section className="creator-pipeline-section" aria-label="Pipeline credentials"><div className="creator-section-heading"><div><h3><Key />API credentials</h3><p>A credential can publish to this station on your behalf.</p></div>{invited && <Button variant="ghost" disabled={tokenBusy || tokensLoading} onClick={() => void loadTokens()}>Reload credentials</Button>}</div>
      {!invited ? <p className="creator-note">API credentials require an invited account. They are unavailable in trusted local mode.</p> : <>

        {secret && <div className="creator-pipeline-secret" role="region" aria-label="New API credential"><strong>Copy this credential now.</strong><p>It is shown once. Keep it in your pipeline’s secret storage.</p><code>{secret.value}</code><div><span>Expires {expiry(secret.credential.expires_at)}</span><Button onClick={() => void copy()}>{copied ? <Check /> : <Copy />}{copied ? "Copied" : "Copy credential"}</Button><Button variant="ghost" onClick={() => { setSecret(null); setCopied(false); }}>Hide credential</Button></div></div>}
        <form className="station-form creator-token-form" onSubmit={event => { event.preventDefault(); void issue(); }}>
          <div className="station-editor-grid"><label className="form-field">Credential name<Input value={name} maxLength={80} disabled={tokenBusy || tokensLoading || !!secret || issueUncertain || !canIssue} placeholder="My publishing tool" onChange={event => setName(event.target.value)} /></label><label className="form-field">Expires in<Select value={days} disabled={tokenBusy || tokensLoading || !!secret || issueUncertain || !canIssue} onValueChange={setDays}><SelectTrigger aria-label="Credential expiry"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="7">7 days</SelectItem><SelectItem value="30">30 days</SelectItem><SelectItem value="90">90 days</SelectItem></SelectContent></Select></label></div>
          <label className="form-choice creator-token-generation"><input type="checkbox" checked={allowGeneration} disabled={tokenBusy || tokensLoading || !!secret || issueUncertain || !canAllowGeneration} onChange={event => setAllowGeneration(event.target.checked)} /><span>Allow segment generation<small>Generation uses the station’s usage limit.</small></span></label>
          <StationFormActions error={tokenError} status={tokenBusy ? "Updating credentials…" : undefined}><Button type="button" variant="ghost" disabled={tokenBusy || tokensLoading || !!secret || issueUncertain} onClick={onClose}>Cancel</Button><Button type="submit" disabled={!name.trim() || tokenBusy || tokensLoading || !!secret || issueUncertain || !canIssue || tokens.filter(value => tokenState(value) === "Active").length >= 5}><Plus />Create credential</Button></StationFormActions>
        </form>
        {tokensLoading && <p className="creator-note" role="status">Loading credentials…</p>}
        {!tokensLoading && !tokens.length && <p className="page-empty">No credentials have been created for this station.</p>}
        <div className="creator-token-list">{tokens.map(value => <div key={value.id}><div><strong>{value.name}</strong><small>Expires {expiry(value.expires_at)} · {value.allow_generation ? "Generation allowed" : "Publishing only"}</small></div><Badge variant="outline">{tokenState(value)}</Badge>{tokenState(value) === "Active" && <Button variant="ghost" disabled={tokenBusy || tokensLoading} onClick={() => void revoke(value)} aria-label={`Revoke ${value.name} credential`}>Revoke</Button>}</div>)}</div>
      </>}
    </section>
    <section className="creator-pipeline-section" aria-label="Station running order"><div className="creator-section-heading"><div><h3>Running order</h3></div><Button variant="ghost" disabled={programBusy || programLoading} onClick={() => void loadProgram()}>Reload running order</Button></div>
      {programLoading && <p className="creator-note" role="status">Loading running order…</p>}
      {!programLoading && program && !included.length && <p className="page-empty">Published segments use the station’s usual order.</p>}
      <ol className="creator-running-order">{included.map((entry, index) => { const publication = publications.find(value => value.id === entry.publication_id), eligible = publication && eligiblePublication(publication, station); return <li key={entry.id}><div><strong>{publication?.story.title || "Saved publication"}</strong>{!eligible && <small>Unavailable for new selection</small>}</div><div className="creator-order-controls"><Button size="icon" variant="ghost" disabled={locked || index === 0 || !eligible} onClick={() => move(index, -1)} aria-label={`Move ${publication?.story.title || "publication"} up`}><ArrowUp /></Button><Button size="icon" variant="ghost" disabled={locked || index === included.length - 1 || !eligible} onClick={() => move(index, 1)} aria-label={`Move ${publication?.story.title || "publication"} down`}><ArrowDown /></Button><Button size="icon" variant="ghost" disabled={locked} onClick={() => void apply({ action: "remove", publication_id: entry.publication_id })} aria-label={`Remove ${publication?.story.title || "publication"} from running order`}><Trash /></Button></div></li>; })}</ol>
      {!!available.length && <div className="creator-order-available"><h4>Available segments</h4>{available.map(value => <div key={value.id}><strong>{value.story.title}</strong><Button variant="outline" disabled={locked} onClick={() => void apply({ action: "enqueue", publication_id: value.id })} aria-label={`Add ${value.story.title} to running order`}><Plus />{program?.entries.some(entry => entry.publication_id === value.id && !entry.included) ? "Add back" : "Add"}</Button></div>)}</div>}
      {!programLoading && program && !included.length && !available.length && <p className="creator-note">Publish an eligible segment to add it here.</p>}
      {programNotice && <p className="voice-saved" role="status"><Check />{programNotice}</p>}{programError && <p className="voice-form-error" role="alert">{programError}<ReportProblemButton fromError /></p>}{uncertain && <div className="creator-program-retry"><Button disabled={programBusy || programLoading || !canProgram} variant="outline" onClick={() => void apply()}>Retry change</Button><Button disabled={programBusy || programLoading} variant="ghost" onClick={() => { attempt.current = null; setUncertain(false); setProgramError(""); }}>Dismiss retry</Button><p className="creator-note">Dismissing clears this retry. A change already saved stays applied.</p></div>}
    </section>
  </div></DialogContent></Dialog>;
}
