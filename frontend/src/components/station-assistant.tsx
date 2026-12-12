import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { Sparkle } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions } from "@/components/station-form-actions";
import { Loader } from "@/components/loader";
import { api, type Channel, type CreateStation, type StationOptions } from "@/lib/api";
import { accountAuthority, isCurrentAccount } from "@/lib/session";
import { hasCapability } from "@/lib/access";
import { formatChoices } from "@/lib/formats";
import { useStationAssistant } from "@/hooks/use-station-assistant";
import "./station-assistant.css";
const toggle = (values: string[], id: string) => values.includes(id) ? values.filter(value => value !== id) : [...values, id];
function ChoiceList({ label, choices, selected, onChange, disabled }: { label: string; choices: { id: string; name: string }[]; selected: string[]; onChange: (ids: string[]) => void; disabled: boolean }) {
 return <fieldset className="form-section"><legend>{label}</legend><div className="station-choice-list">{choices.map(value => <label key={value.id} className="form-choice"><input type="checkbox" checked={selected.includes(value.id)} disabled={disabled} onChange={() => onChange(toggle(selected, value.id))} /><span>{value.name}</span></label>)}</div></fieldset>;
}
function CatalogChoices({ options, sources, topics, onSources, onTopics, disabled }: { options: StationOptions; sources: string[]; topics: string[]; onSources: (ids: string[]) => void; onTopics: (ids: string[]) => void; disabled: boolean }) {
 return <div className="station-scope-grid"><ChoiceList label="Topics" choices={options.topics.filter(value => value.enabled)} selected={topics} onChange={onTopics} disabled={disabled} /><ChoiceList label="Permitted sources" choices={options.sources.filter(value => value.enabled)} selected={sources} onChange={onSources} disabled={disabled} /></div>;
}
export function AssistantDraftStarter({ options, onCreated, onBack, onBusyChange }: { options: StationOptions; onCreated: (station: Channel, draft: CreateStation) => void; onBack: () => void; onBusyChange: (value: boolean) => void }) {
 const [mode, setMode] = useState<"original_only" | "catalog">("original_only"), [topics, setTopics] = useState(options.topics.filter(value => value.enabled).map(value => value.id)), [sources, setSources] = useState(options.sources.filter(value => value.enabled).map(value => value.id));
 const [busy, setBusy] = useState(false), [error, setError] = useState("");
 const generation = useRef(accountAuthority().generation).current, pending = useRef<AbortController | null>(null);
 useEffect(() => { onBusyChange(busy); return () => onBusyChange(false); }, [busy]);
 useEffect(() => () => pending.current?.abort(), []);
 const create = async () => {
  const control = new AbortController(); pending.current = control; setBusy(true); setError("");
  const draft: CreateStation = { name: "Untitled station", description: "", visibility: "private", publication_mode: "manual", source_mode: mode, topic_ids: mode === "catalog" ? topics : [], source_ids: mode === "catalog" ? sources : [] };
  try { const station = await api.createStation(draft, control.signal); if (!control.signal.aborted && isCurrentAccount(generation)) onCreated(station, draft); }
  catch (error) { if (!control.signal.aborted && isCurrentAccount(generation)) setError(error instanceof Error ? error.message : "Please try again."); }
  finally { if (!control.signal.aborted && isCurrentAccount(generation)) setBusy(false); }
 };
 return <form className="station-form" onSubmit={event => { event.preventDefault(); void create(); }}><fieldset className="form-section"><legend>Where do your stories start?</legend><label className="form-choice"><input type="radio" name="assistant-source-mode" checked={mode === "original_only"} disabled={busy} onChange={() => setMode("original_only")} /><span><strong>Write my own stories</strong></span></label><label className="form-choice"><input type="radio" name="assistant-source-mode" checked={mode === "catalog"} disabled={busy} onChange={() => setMode("catalog")} /><span><strong>Use news sources</strong></span></label></fieldset>{mode === "catalog" && <CatalogChoices options={options} topics={topics} sources={sources} onTopics={setTopics} onSources={setSources} disabled={busy} />}<StationFormActions error={error} status="Suggestions use the station’s usage limit."><Button type="button" variant="ghost" disabled={busy} onClick={onBack}>Back to ordinary setup</Button><Button disabled={busy || mode === "catalog" && !topics.length}>{busy && <Loader />}Create private station</Button></StationFormActions></form>;
}
export function StationAssistant({ station, options, onSaved, onClose }: { station: Channel; options: StationOptions; onSaved: (value: Channel) => void; onClose: () => void }) {
 const assistant = useStationAssistant(station, onSaved), { proposal, job } = assistant;
 const session = accountAuthority().session, canGenerate = hasCapability(session, "new_production") && hasCapability(session, "write_scripts") && hasCapability(session, "create_stations"), canApply = hasCapability(session, "create_stations");
 const locked = assistant.busy || assistant.loading || assistant.uncertain || job?.status === "running";
 const stale = !!job && job.settings_version !== (station.settings_version || 1);
 const change = (value: Partial<NonNullable<typeof proposal>>) => { if (proposal) assistant.setProposal({ ...proposal, ...value }); };
 return <section className="station-assistant station-form" aria-label="Station setup assistant"><div><h2>Shape your station.</h2><p className="creator-note">Suggestions stay private and editable.</p></div>
 <label className="form-field">Purpose or setup question<Textarea aria-label="Purpose or setup question" maxLength={2000} rows={3} disabled={locked} value={assistant.prompt} placeholder="A weekly science station for curious beginners. What format and length would work?" onChange={event => assistant.setPrompt(event.target.value)} /></label>
 {(assistant.loading || job?.status === "running") && <p role="status" className="creator-note"><Loader />{assistant.loading ? "Loading saved suggestions…" : "Preparing private suggestions… You can leave and return."}</p>}
 {job?.status === "failed" && <p role="alert" className="voice-form-error">{job.error?.message || "Suggestions did not finish. Your station is preserved."}<ReportProblemButton fromError /></p>}
 {!canGenerate && <p className="plan-access-note">Creator or Studio access is required for suggestions. Your station stays available.</p>}
 <StationFormActions error={assistant.error} status="Suggestions use the station’s usage limit."><Button variant="ghost" disabled={assistant.busy} onClick={onClose}>Close assistant</Button>{job?.status === "running" && !assistant.monitor && <Button variant="outline" onClick={assistant.checkProgress}>Check progress</Button>}{assistant.conflict || stale && !assistant.applied ? <Button variant="outline" disabled={locked} onClick={() => void assistant.reload()}>Reload saved station</Button> : <Button disabled={assistant.busy || assistant.loading || job?.status === "running" || !canGenerate || !assistant.prompt.trim()} onClick={() => void assistant.generate()}><Sparkle />{assistant.uncertain ? "Retry same request" : job ? "Request new suggestions" : "Request suggestions"}</Button>}</StationFormActions>
 {proposal && <div className="station-assistant-proposal" aria-label="Editable setup suggestions"><div><h3>Review your suggestions.</h3><p>{proposal.explanation}</p></div><label className="form-field">Suggested station name<Input aria-label="Suggested station name" maxLength={100} value={proposal.name} disabled={locked || assistant.applied} onChange={event => change({ name: event.target.value })} /></label><label className="form-field">Suggested description<Textarea aria-label="Suggested description" maxLength={800} rows={3} value={proposal.description} disabled={locked || assistant.applied} onChange={event => change({ description: event.target.value })} /></label>
 <label className="form-field">Suggested station brief<Textarea aria-label="Suggested station brief" maxLength={1000} rows={3} value={proposal.brief || ""} disabled={locked || assistant.applied} onChange={event => change({ brief: event.target.value })} /></label>
 {station.source_mode === "catalog" && <CatalogChoices options={options} topics={proposal.topic_ids} sources={proposal.source_ids} onTopics={topic_ids => change({ topic_ids })} onSources={source_ids => change({ source_ids })} disabled={locked || assistant.applied} />}
 <fieldset className="form-section"><legend>Presentation formats</legend>{formatChoices.map(([id, detail]) => <label className="form-choice" key={id}><input type="checkbox" disabled={locked || assistant.applied} checked={proposal.allowed_formats.includes(id)} onChange={() => change({ allowed_formats: toggle(proposal.allowed_formats, id) })} /><span>{detail.label}</span></label>)}</fieldset>
 <div className="station-editor-grid"><label className="form-field">Explanation depth<Select value={proposal.preferred_depth} disabled={locked || assistant.applied} onValueChange={preferred_depth => change({ preferred_depth })}><SelectTrigger aria-label="Suggested explanation depth"><SelectValue /></SelectTrigger><SelectContent>{["auto", "brief", "standard", "deep"].map(value => <SelectItem key={value} value={value}>{value[0].toUpperCase() + value.slice(1)}</SelectItem>)}</SelectContent></Select></label></div>
 <StationFormActions success={assistant.applied ? 1 : 0} status={assistant.applied ? "Suggestions applied." : undefined}><Button variant="ghost" disabled={assistant.busy} onClick={() => assistant.setProposal(null)}>Decline suggestions</Button><Button disabled={locked || assistant.applied || stale || assistant.conflict || !canApply || !proposal.name.trim() || !proposal.allowed_formats.length} onClick={() => void assistant.apply()}>Apply suggestions</Button></StationFormActions></div>}
 </section>;
}
