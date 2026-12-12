import { useEffect, useRef, useState } from "react";
import { Check, SlidersHorizontal } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { FormatChoices } from "@/components/format-choices";
import { api, ApiError, type Channel, type CurationSettings } from "@/lib/api";
import { formatLabel, formats } from "@/lib/formats";

const policyFor = (channel: Channel): CurationSettings => ({...channel.curation || {stories_per_show:5,max_age_hours:336,diversity:"balanced"},allowed_formats:(channel.curation?.allowed_formats || ["two_host"]).filter(format=>formats[format]),preferred_depth:channel.curation?.preferred_depth || "auto"});
const depths = {auto:"Auto",brief:"Brief",standard:"Standard",deep:"Deep"} as const;
const depthHelp = {
  auto: "Follows each story: quick takes for light items, long-form when the reporting is rich.",
  brief: "Short: quick takes and short explainers. Never long-form.",
  standard: "Complete explanations of a few minutes. Never long-form.",
  deep: "Fuller treatments: long-form whenever the reporting is rich enough.",
} as const;
const message = (error: unknown) => error instanceof Error ? error.message : "Station preferences could not be saved.";

export function CurationSettingsForm({channel,onSaved,publishers,topics}: {channel:Channel;onSaved:(value:Channel)=>void;publishers:string[];topics:string[]}) {
  const { success, showSuccess } = useSaveFeedback();
  const [editing,setEditing] = useState(false);
  const [labels,setLabels] = useState(channel.labels);
  const [policy,setPolicy] = useState(policyFor(channel));
  const [version,setVersion] = useState(channel.settings_version || 1);
  const [saving,setSaving] = useState(false);
  const [conflict,setConflict] = useState(false);
  const [error,setError] = useState("");
  const [saved,setSaved] = useState(false);
  const controller = useRef<AbortController | null>(null);
  const mounted = useRef(true);
  useEffect(() => { mounted.current=true;return () => {mounted.current=false;controller.current?.abort();}; },[channel.id]);
  const begin = (value=channel) => {
    setLabels(value.labels);setPolicy(policyFor(value));setVersion(value.settings_version || 1);
    setError("");setSaved(false);setConflict(false);setEditing(true);
  };
  const fixedScope=channel.source_mode==="original_only"||channel.source_mode==="agent_session";
  const valid = !!policy.allowed_formats?.length && (fixedScope || labels.length>0) && Number.isInteger(policy.stories_per_show) && policy.stories_per_show>=1 && policy.stories_per_show<=15 && Number.isInteger(policy.max_age_hours) && policy.max_age_hours>=1 && policy.max_age_hours<=336;
  const save = async () => {
    setSaving(true);setError("");
    const request=new AbortController();controller.current=request;
    try {
      const updated=await api.saveCuration(channel.id,version,labels,policy,request.signal);
      if (request.signal.aborted || !mounted.current) return;
      if (!await showSuccess(request.signal)) return;
      if (request.signal.aborted || !mounted.current) return;
      onSaved(updated);setEditing(false);setSaved(true);
    } catch(error) {
      if (!request.signal.aborted && mounted.current) {setError(message(error));setConflict(error instanceof ApiError && error.status===409);}
    } finally {if (mounted.current) setSaving(false);}
  };
  const reload = async () => {
    setSaving(true);
    try {const updated=(await api.channels()).find(value=>value.id===channel.id);if (updated && mounted.current) {onSaved(updated);begin(updated);}}
    catch(error) {if (mounted.current) setError(message(error));}
    finally {if (mounted.current) setSaving(false);}
  };
  const current=policyFor(channel);
  return <section className="station-curation" aria-label="Station curation">
    <SectionHeading title="What airs" actions={!editing && <Button variant="outline" onClick={()=>begin()}><SlidersHorizontal />Edit curation</Button>} />
    {saved && <p className="voice-saved" role="status"><Check />Preferences saved. They apply to upcoming conversations.</p>}
    {!editing ? <div className="curation-summary"><p>{channel.labels.join(" · ")}</p><span>{current.stories_per_show} stories lined up · {current.max_age_hours / 24 >= 1 ? `${Number((current.max_age_hours / 24).toFixed(1))} day` : `${current.max_age_hours} hour`} window · {current.diversity === "balanced" ? "Balanced lineup" : "Priority order"}</span><span>{[...(current.allowed_formats || []).map(formatLabel),`${depths[current.preferred_depth || "auto"]} depth`,"Length follows the reporting"].join(" · ")}</span>{!!current.sources?.length && <span>{current.sources.map(source=>`${source.publisher}: ${source.weight>1 ? "prefer" : source.weight<1 ? "less often" : "standard"}`).join(" · ")}</span>}</div> : <form className="station-form curation-editor" onSubmit={event=>{event.preventDefault();void save();}}>
      {!fixedScope && <fieldset className="form-section" aria-labelledby="curation-topics" disabled={saving}><h3 id="curation-topics">Eligible topics <small>{labels.length} selected</small></h3><div className="topic-choices">{topics.map(topic=><label className="form-choice" key={topic}><input type="checkbox" checked={labels.includes(topic)} onChange={event=>setLabels(previous=>event.target.checked ? topics.filter(value=>previous.includes(value)||value===topic) : previous.filter(value=>value!==topic))} /><span>{topic}</span></label>)}</div></fieldset>}
      <FormatChoices value={policy} onChange={value=>setPolicy(previous=>({...previous,...value}))} hosts={channel.hosts} disabled={saving} />
      <div className="form-field"><label htmlFor="curation-depth">Explanation depth</label><Select value={policy.preferred_depth} disabled={saving} onValueChange={value=>setPolicy(previous=>({...previous,preferred_depth:value as CurationSettings["preferred_depth"]}))}><SelectTrigger id="curation-depth" aria-describedby="curation-depth-help"><SelectValue/></SelectTrigger><SelectContent>{Object.entries(depths).map(([value,label])=><SelectItem key={value} value={value}>{label}</SelectItem>)}</SelectContent></Select><p className="settings-help" id="curation-depth-help">{depthHelp[policy.preferred_depth || "auto"]}</p></div>
      <div className="form-field"><span>Length</span><p className="settings-help">The writer decides from the reporting. A story never runs longer than its sources support, and one recording is at most 10 minutes.</p></div>
      <div className="station-editor-grid"><div className="form-field"><label htmlFor="curation-stories">Stories lined up at once</label><Input id="curation-stories" type="number" min={1} max={15} step={1} value={policy.stories_per_show || ""} disabled={saving} onChange={event=>setPolicy(previous=>({...previous,stories_per_show:Number(event.target.value)}))}/></div><label className="form-field">Story age window (hours)<Input type="number" min={1} max={336} step={1} value={policy.max_age_hours || ""} disabled={saving} onChange={event=>setPolicy(previous=>({...previous,max_age_hours:Number(event.target.value)}))}/></label><div className="form-field"><label htmlFor="curation-order">Lineup selection</label><Select value={policy.diversity} disabled={saving} onValueChange={value=>setPolicy(previous=>({...previous,diversity:value as CurationSettings["diversity"]}))}><SelectTrigger id="curation-order" aria-label="Lineup selection"><SelectValue /></SelectTrigger><SelectContent><SelectItem value="balanced">Balanced · varied topics and sources</SelectItem><SelectItem value="priority">Priority · highest-ranked stories first</SelectItem></SelectContent></Select></div></div>

      {channel.source_mode!=="agent_session" && !!publishers.length && <fieldset className="form-section publisher-settings" aria-labelledby="curation-publishers" disabled={saving}><h3 id="curation-publishers">Publisher priorities <small>{publishers.length} publishers</small></h3><p className="settings-help">Priority changes airtime, not source eligibility.</p><div className="publisher-choices">{publishers.map((publisher,index)=><div className="form-field" key={publisher}><label htmlFor={`curation-source-${index}`}>{publisher}</label><Select disabled={saving} value={String(policy.sources?.find(source=>source.publisher===publisher)?.weight || 1)} onValueChange={value=>setPolicy(previous=>({...previous,sources:[...(previous.sources || []).filter(source=>source.publisher!==publisher),...(Number(value)!==1 ? [{publisher,weight:Number(value)}] : [])]}))}><SelectTrigger id={`curation-source-${index}`} aria-label={`${publisher} priority`}><SelectValue/></SelectTrigger><SelectContent><SelectItem value="0.5">Less often</SelectItem><SelectItem value="1">Standard</SelectItem><SelectItem value="1.5">Prefer</SelectItem></SelectContent></Select></div>)}</div></fieldset>}
      <StationFormActions success={success} error={error} status={saving ? "Saving preferences…" : undefined}>{conflict && <Button type="button" variant="outline" disabled={saving} onClick={()=>void reload()}>Reload preferences</Button>}<Button type="button" variant="ghost" disabled={saving} onClick={()=>{setEditing(false);setError("");}}>Cancel</Button><Button type="submit" disabled={saving||conflict||!valid}>{saving && <Loader />}Save preferences</Button></StationFormActions>
    </form>}
  </section>;
}
