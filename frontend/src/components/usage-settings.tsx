import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { Check, SlidersHorizontal } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, ApiError, type Channel, type ModelRate, type Pricing, type UsageReport } from "@/lib/api";
import { formatUSD as usd, formatCount as count, estimatedCost, usageStageLabel } from "@/lib/usage-display";
import { formatRateUSD } from "@/lib/money";

const message = (error:unknown) => error instanceof Error ? error.message : "Usage could not be loaded.";
type Draft = { model: Pricing["models"][number];input:string;output:string;cached:string };
const drafts = (pricing:Pricing): Draft[] => pricing.models.map(model=>({model,input:model.rate ? String(model.rate.input_per_million) : "",output:model.rate ? String(model.rate.output_per_million) : "",cached:model.rate ? String(model.rate.cached_input_per_million) : ""}));
const rateIdentity = (model: Pricing["models"][number]) => JSON.stringify([model.name,model.model,model.namespace]);

export function UsageSettings({channel, modelRevision = 0}: {channel:Channel|null; modelRevision?:number}) {
  const [days,setDays] = useState(30);
  const [scope,setScope] = useState("all");
  const [report,setReport] = useState<UsageReport|null>(null);
  const [pricing,setPricing] = useState<Pricing|null>(null);
  const [draft,setDraft] = useState<Draft[]>([]);
  const [editing,setEditing] = useState(false);
  const [loading,setLoading] = useState(true);
  const [error,setError] = useState("");
  const [priceError,setPriceError] = useState("");
  const [saving,setSaving] = useState(false);
  const [saved,setSaved] = useState(false);
  const [conflict,setConflict] = useState(false);
  const [retry,setRetry] = useState(0);
  const mounted=useRef(true);
  const saveController=useRef<AbortController|null>(null);
  useEffect(()=>{mounted.current=true;return()=>{mounted.current=false;saveController.current?.abort();};},[]);
  useEffect(()=>{
    const controller=new AbortController();let active=false;
    setLoading(true);setError("");setReport(null);
    const load=async()=>{
      if (active || document.hidden) return;active=true;
      try {const data=await api.usage(days,scope==="all" ? "" : scope,controller.signal);if (!controller.signal.aborted) {setReport(data);setError("");}}
      catch(error) {if (!controller.signal.aborted) setError(message(error));}
      finally {active=false;if (!controller.signal.aborted) setLoading(false);}
    };
    void load();const timer=window.setInterval(()=>void load(),15000);
    const focus=()=>void load();window.addEventListener("focus",focus);document.addEventListener("visibilitychange",focus);
    return()=>{controller.abort();clearInterval(timer);window.removeEventListener("focus",focus);document.removeEventListener("visibilitychange",focus);};
  },[days,scope,retry]);
  useEffect(()=>{
    const controller=new AbortController();
    void api.pricing(controller.signal).then(value=>{if (!controller.signal.aborted) {setPricing(value);setDraft(drafts(value));setEditing(false);setConflict(false);setPriceError("");setSaved(false);}}).catch(error=>{if (!controller.signal.aborted) setPriceError(message(error));});
    return()=>controller.abort();
  },[modelRevision]);
  const reloadRates=async()=>{
    setSaving(true);const controller=new AbortController();saveController.current=controller;
    try {const value=await api.pricing(controller.signal);if (mounted.current && !controller.signal.aborted) {setPricing(value);setDraft(drafts(value));setConflict(false);setPriceError("");}}
    catch(error) {if (mounted.current && !controller.signal.aborted) setPriceError(message(error));}
    finally {if (mounted.current) setSaving(false);}
  };
  const valid=draft.length>0 && draft.every(value=>[value.input,value.output,value.cached].every(price=>price.trim()!=="" && Number.isFinite(Number(price)) && Number(price)>=0 && Number(price)<=10000));
  const save=async()=>{
    if (!pricing || !valid) return;setSaving(true);setPriceError("");setSaved(false);
    const controller=new AbortController();saveController.current=controller;
    const rates:ModelRate[]=[...new Map(draft.map(value=>[rateIdentity(value.model),{provider:value.model.name,model:value.model.model,namespace:value.model.namespace,input_per_million:Number(value.input),output_per_million:Number(value.output),cached_input_per_million:Number(value.cached),source:"Custom rate"}])).values()];
    try {const value=await api.savePricing(pricing.settings.version,rates,controller.signal);if (mounted.current && !controller.signal.aborted) {setPricing(value);setDraft(drafts(value));setEditing(false);setSaved(true);}}
    catch(error) {if (mounted.current && !controller.signal.aborted) {setPriceError(message(error));setConflict(error instanceof ApiError && error.status===409);}}
    finally {if (mounted.current) setSaving(false);}
  };
  const total=report?.total;
  const spend=total && total.unpriced_requests===total.requests && total.requests>0 ? "Not yet priced" : total ? `${usd(total.estimated_usd)}${total.unpriced_requests ? "+" : ""}` : "—";
  return <section className="settings-page" aria-label="Usage and costs">
    <SectionHeading title="Costs" />
    <div className="usage-toolbar"><div className="period-choices" aria-label="Usage period">{[[1,"24 hours"],[7,"7 days"],[30,"30 days"],[0,"All time"]].map(([value,label])=><Button key={value} variant="ghost" aria-pressed={days===value} onClick={()=>setDays(Number(value))}>{label}</Button>)}</div><Select value={scope} onValueChange={setScope}><SelectTrigger aria-label="Usage scope"><SelectValue/></SelectTrigger><SelectContent><SelectItem value="all">All activity</SelectItem>{channel && <SelectItem value={channel.id}>{channel.name}</SelectItem>}</SelectContent></Select></div>
    {error && <p role="alert" className="voice-form-error">{error} <Button variant="ghost" onClick={()=>setRetry(value=>value+1)}>Retry usage</Button><ReportProblemButton fromError /></p>}
    {loading ? <p role="status" className="settings-help"><Loader /> Loading usage</p> : <>
      <div className="usage-overview"><div><span className="section-kicker">Estimated provider spend</span><strong data-testid="estimated-spend">{spend}</strong>{(!total || total.unpriced_requests > 0) && <p>{!total ? "Usage is unavailable. Retry to see the latest totals." : `${count(total.unpriced_requests)} requests have no complete cost estimate. The amount shown is partial.`}</p>}</div>{total && <dl><div><dt>Provider requests</dt><dd>{count(total.requests)}</dd></div><div><dt>Retries</dt><dd>{count(total.retries)}</dd></div><div><dt>Unknown usage</dt><dd>{count(total.unknown_usage)}</dd></div></dl>}</div>
      {report && <p className="tracking-note">Totals exclude production before {new Date(report.tracking_started_at).toLocaleDateString()}.</p>}
      {!!report?.recording_failures && <p role="alert" className="voice-form-error">{report.recording_failures} provider attempts could not be saved. These totals are incomplete.<ReportProblemButton fromError /></p>}
      {report && <section className="usage-section" aria-label="Usage by activity"><h2>Where it goes</h2>{!total?.requests ? <div className="usage-empty"><h3>Your next conversation starts the ledger.</h3><p>Dialogue, factual review, recordings, transitions, and voice previews will appear here as they happen.</p></div> : <div className="activity-rows">{report.stages.map(stage=><div key={stage.stage}><span>{usageStageLabel(stage.stage)}<small>{count(stage.requests)} requests{stage.failed_requests ? ` · ${stage.failed_requests} HTTP/network errors` : ""}{stage.unpriced_requests ? ` · ${stage.unpriced_requests} unpriced` : ""}</small></span><strong>{estimatedCost(stage.estimated_usd,stage.unpriced_requests,stage.requests)}</strong></div>)}</div>}</section>}
      {!!report?.models.length && <section className="usage-section" aria-label="Usage by model"><h2>Reported tokens, by model</h2><div className="model-usage">{report.models.map(model=><article key={`${model.provider}:${model.model}:${model.namespace}`}><div><h3>{model.model}</h3><p>{model.provider} · {count(model.requests)} requests</p></div><dl><div><dt>Input</dt><dd>{count(model.input_tokens)}</dd></div><div><dt>Output</dt><dd>{count(model.output_tokens)}</dd></div><div><dt>Cached input</dt><dd>{count(model.cached_input_tokens)}</dd></div></dl>{!!model.unknown_usage && <p className="settings-help">Usage was not reported for {model.unknown_usage} requests.</p>}</article>)}</div></section>}
    </>}
    <section id="model-pricing" className="usage-section model-rates" aria-label="Model pricing"><SectionHeading title="Model rates" description="USD per million tokens. Roles using the same model share one rate." actions={!editing && !!pricing?.models.length && <Button variant="outline" onClick={()=>{setEditing(true);setSaved(false);setDraft(drafts(pricing!));}}><SlidersHorizontal/>Edit rates</Button>} />
      {saved && <p className="voice-saved" role="status"><Check/>Rates saved for future requests.</p>}
      {pricing && !pricing.models.length && <p className="settings-help">No paid provider is configured.</p>}
      <form onSubmit={event=>{event.preventDefault();void save();}}>{draft.map((value,index)=><article className="rate-row" key={`${rateIdentity(value.model)}:${value.model.role}:${index}`}><div><h3>{value.model.role}</h3><p>{value.model.model}</p><small>{value.model.rate?.source || "No rate configured"}</small>{!value.model.tracking_available && <p className="voice-form-error">This adapter does not report request usage. Its activity is missing from the ledger.</p>}</div><div className="rate-fields">{([['input','Input'],['output','Output'],['cached','Cached input']] as const).map(([key,label])=><label key={key}>{label}{editing ? <Input aria-label={`${value.model.role} ${label.toLowerCase()} price`} type="number" min={0} max={10000} step="any" required disabled={saving} value={value[key]} onChange={event=>setDraft(previous=>previous.map(row=>rateIdentity(row.model)===rateIdentity(value.model) ? {...row,[key]:event.target.value} : row))}/> : <strong>{value[key]!=="" ? formatRateUSD(Number(value[key])) : "Unset"}</strong>}</label>)}</div></article>)}
      {priceError && <p role="alert" className="voice-form-error">{priceError} {!pricing && <Button type="button" variant="ghost" disabled={saving} onClick={()=>void reloadRates()}>Retry rates</Button>}<ReportProblemButton fromError /></p>}
      {editing && <div className="voice-settings-actions"><p>Estimates exclude credits, taxes and server costs; use zero for free-tier usage.</p><div>{conflict && <Button type="button" variant="outline" disabled={saving} onClick={()=>void reloadRates()}>Reload rates</Button>}<Button type="button" variant="ghost" disabled={saving} onClick={()=>{setEditing(false);setPriceError("");setConflict(false);if(pricing)setDraft(drafts(pricing));}}>Cancel</Button><Button type="submit" disabled={saving||conflict||!valid}>{saving && <Loader />}Save rates</Button></div></div>}
      </form>
      <p className="settings-help">These are usage estimates, not an invoice. <a href="https://ai.google.dev/gemini-api/docs/pricing" target="_blank" rel="noopener noreferrer">Check Google’s current pricing</a>.</p>
    </section>
  </section>;
}
