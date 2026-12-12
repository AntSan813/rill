import { ReportProblemButton } from "@/components/listener-reporter";
import { sourceAddressLabel, sourceKindLabel } from "@/lib/sources";
import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowSquareOut, Clock, Database, Plus, WarningCircle } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { AdminInspect } from "@/components/admin-inspect";
import { PageHeader, SectionHeading } from "@/components/page-header";
import { PipelineHealth, PipelineOverview, StoryTrace } from "@/components/admin-pipeline";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { FullerEvidenceFields, FullerEvidenceReadback } from "@/components/fuller-evidence";
import { FullArticlesAdmin } from "@/components/full-articles-admin";
import { SourcePreview } from "@/components/source-preview";
import { feedHost, linkedArticleHosts, fullArticleAPI, type FullArticleDefaults, type SourceCaptureStats } from "@/lib/fuller-evidence-api";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, ApiError, published, SOURCE_ARTICLE_HOST_LIMIT, SOURCE_PUBLISHER_MAX_BYTES, WEBSITE_MIN_INTERVAL_MINUTES, type Channel, type Connection, type FetchDetail, type Pipeline, type PipelineEvent, type PipelineFlow, type ReportDetail, type Show, type SourceConfig, type Story, type StoryDetail, type Topic } from "@/lib/api";
import { pipelineExplanation, sourceFailure } from "@/lib/pipeline-copy";
import { useTabContentMotion } from "@/hooks/use-tab-motion";

const message=(error:unknown)=>error instanceof Error ? error.message : "This operation could not be completed.";
const terms=(value:string)=>Array.from(new Set(value.split(",").map(term=>term.trim()).filter(Boolean)));
const when=(value?:string)=>value ? published(value) : "Not yet";
const emptyTopic=():Topic=>({id:"",version:0,name:"",description:"",keywords:[],enabled:true});
const emptySource=():SourceConfig=>({id:"",version:0,name:"",kind:"rss",url:"",categories:[],access:"public",enabled:true});
type Detail={kind:"fetch";value:FetchDetail}|{kind:"report";value:ReportDetail}|{kind:"story";value:StoryDetail}|{kind:"edition";value:Show};

const PipelineMap = lazy(() => import("@/components/pipeline-map"));
export type AdminStudioTab = "pipeline" | "map" | "topics" | "sources" | "editions";
const tabLabels: Record<AdminStudioTab, string> = { pipeline: "Pipeline", map: "Map", topics: "Topics", sources: "Sources", editions: "Queues" };

/** Pipeline records and the shared catalog; each admin page shows the tabs it owns. */
export function AdminStudio({channel,onCatalogSaved,tabs,title,inspect}:{channel:Channel|null;onCatalogSaved:()=>Promise<void>;tabs:AdminStudioTab[];title:string;inspect?:{kind:Detail["kind"];id:string}}){
  const [snapshot,setSnapshot]=useState<Pipeline|null>(null);
  const [stories,setStories]=useState<Story[]>([]);
  const [error,setError]=useState("");
  const [epoch,setEpoch]=useState(0);
  const [topic,setTopic]=useState<Topic|null>(null);
  const [source,setSource]=useState<SourceConfig|null>(null);
  const [tab,setTab]=useState<string>(tabs[0]);
  const [flow,setFlow]=useState<PipelineFlow|null>(null);
  const [flowError,setFlowError]=useState("");
  const [captureStats,setCaptureStats]=useState<SourceCaptureStats[]>([]);
  const [captureFrom,setCaptureFrom]=useState("");
  const [captureError,setCaptureError]=useState("");
  const [detail,setDetail]=useState<Detail|null>(null);
  const [detailOpen,setDetailOpen]=useState(false);
  const [detailError,setDetailError]=useState("");
  const [detailBusy,setDetailBusy]=useState(false);
  const detailRequest=useRef<AbortController|null>(null);
  const page=useRef<HTMLElement>(null),scroller=useRef<HTMLElement|null>(null),tabPanel=useRef<HTMLDivElement>(null);
  useLayoutEffect(()=>{scroller.current=page.current?.closest<HTMLElement>(".admin-area-panel")||null;});
  useTabContentMotion(tabPanel,scroller,{tab,index:tabs.indexOf(tab as AdminStudioTab),axis:"x"});
  useEffect(()=>{
    const controller=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    const poll=async()=>{
      try {const [next,nextStories]=await Promise.all([api.pipeline(controller.signal,channel?.id),api.stories(controller.signal,channel?.id)]);if(controller.signal.aborted)return;setSnapshot(next);setStories(nextStories);setError("");}
      catch(error){if(!controller.signal.aborted)setError(message(error));}
      finally{if(!controller.signal.aborted)timer=setTimeout(()=>void poll(),5000);}
    };
    void poll();return()=>{controller.abort();clearTimeout(timer);};
  },[epoch,channel?.id]);
  const watchFlow=tabs.includes("pipeline");
  useEffect(()=>{
    if(!watchFlow)return;
    const controller=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    const poll=async()=>{
      try {const next=await api.pipelineFlow(controller.signal);if(controller.signal.aborted)return;setFlow(next);setFlowError("");}
      catch(error){if(!controller.signal.aborted)setFlowError(message(error));}
      finally{if(!controller.signal.aborted)timer=setTimeout(()=>void poll(),30000);}
    };
    void poll();return()=>{controller.abort();clearTimeout(timer);};
  },[epoch,watchFlow]);
  useEffect(()=>{
    if(tab!=="sources")return;
    const controller=new AbortController();let timer:ReturnType<typeof setTimeout>|undefined;
    const poll=async()=>{
      try {const next=await fullArticleAPI.captureStats(controller.signal);if(controller.signal.aborted)return;setCaptureStats(next.sources);setCaptureFrom(next.from);setCaptureError("");}
      catch(error){if(!controller.signal.aborted)setCaptureError(message(error));}
      finally{if(!controller.signal.aborted)timer=setTimeout(()=>void poll(),30000);}
    };
    void poll();return()=>{controller.abort();clearTimeout(timer);};
  },[epoch,tab]);
  useEffect(()=>()=>detailRequest.current?.abort(),[]);
  const saved=async()=>{setEpoch(value=>value+1);try{await onCatalogSaved();}catch(error){setError(message(error));}};
  const open=async(kind:Detail["kind"],id:string|number)=>{
    detailRequest.current?.abort();const controller=new AbortController();detailRequest.current=controller;
    setDetail(null);setDetailOpen(true);setDetailBusy(true);setDetailError("");
    try {
      let next:Detail;
      if(kind==="fetch")next={kind,value:await api.fetchDetail(Number(id),controller.signal)};
      else if(kind==="report")next={kind,value:await api.reportDetail(String(id),controller.signal)};
      else if(kind==="story")next={kind,value:await api.story(String(id),controller.signal)};
      else next={kind,value:await api.edition(String(id),controller.signal)};
      if(!controller.signal.aborted)setDetail(next);
    }catch(error){if(!controller.signal.aborted)setDetailError(message(error));}
    finally{if(!controller.signal.aborted)setDetailBusy(false);}
  };
  // Insights links enter the same authorized, read-only detail path as a row click.
  useEffect(()=>{if(inspect && (inspect.kind!=="fetch" || /^\d+$/.test(inspect.id)))void open(inspect.kind,inspect.id);},[inspect?.kind,inspect?.id]);
  const openEvent=(event:PipelineEvent)=>{
    if(event.story_id)void open("story",event.story_id);
    else if(event.fetch_id)void open("fetch",event.fetch_id);
    else if(event.report_id)void open("report",event.report_id);
    else if(event.show_id)void open("edition",event.show_id);
    else if(event.topic_id)setTopic(snapshot?.topics.find(topic=>topic.id===event.topic_id)||null);
    else if(event.source_id)setSource(snapshot?.sources.find(source=>source.id===event.source_id)||null);
  };
  const current=snapshot?.current_edition || snapshot?.editions.find(edition=>edition.id===snapshot.active_show_id);
  const detailTitle=detail?.kind==="fetch" ? `${detail.value.run.source_name} source check` : detail?.kind==="report" ? detail.value.report.title : detail?.kind==="story" ? detail.value.story.title : detail?.kind==="edition" ? "Saved station queue" : "Pipeline details";
  return <section className="admin-page" aria-label={title} ref={page}>
    <PageHeader title={title} status={tabs.includes("pipeline") && snapshot && <PipelineHealth snapshot={snapshot} flow={flow} error={error} flowError={flowError} stationName={channel?.name}/>}/>
    {error && <div className="admin-error" role="alert"><WarningCircle/><span>The current status could not be loaded.{pipelineExplanation(error,"") && ` ${pipelineExplanation(error,"")}`}{snapshot && " Showing the last successful check."}</span><ReportProblemButton fromError /></div>}
    {!snapshot ? <p className="admin-loading" role="status"><Loader />Checking whether Rill is making stories…</p> : <>
      <Tabs value={tab} onValueChange={setTab} className="admin-tabs">
        {tabs.length>1 && <TabsList aria-label={`${title} sections`} variant="line">{tabs.map(id=><TabsTrigger key={id} value={id}>{tabLabels[id]}{id==="topics" ? <span>{snapshot.topics.length}</span> : id==="sources" ? <span>{snapshot.sources.length}</span> : null}</TabsTrigger>)}</TabsList>}
        <div className="admin-tab-panel" ref={tabPanel}>
        <TabsContent value="pipeline">
          <PipelineOverview snapshot={snapshot} stories={stories} flow={flow} flowError={flowError} stationName={channel?.name} openStory={id=>void open("story",id)} openSource={setSource} openEvent={openEvent}/>
        </TabsContent>
        <TabsContent value="map"><Suspense fallback={<p className="admin-loading" role="status"><Loader />Loading the map…</p>}><PipelineMap sources={snapshot.sources}/></Suspense></TabsContent>
        <TabsContent value="topics">
          <SectionHeading title="Topics" actions={<Button onClick={()=>setTopic(emptyTopic())}><Plus/>Add topic</Button>}/>
          <div className="catalog-grid">{snapshot.topics.map(topic=><article className={`catalog-card ${!topic.enabled ? "catalog-paused" : ""}`} key={topic.id}><div className="catalog-card-top"><Database/><span>{topic.enabled ? "Active topic" : "Paused"}</span><Button variant="ghost" size="icon" aria-label={`Edit ${topic.name} topic`} title="Inspect and edit topic" onClick={()=>setTopic(topic)}><AdminInspect kind="topic"/></Button></div><h3>{topic.name}</h3>{topic.description && <p>{topic.description}</p>}<div className="catalog-tags">{(topic.keywords.length ? topic.keywords.slice(0,6) : ["All connected reports"]).map(word=><span key={word}>{word}</span>)}{topic.keywords.length>6 && <span>+{topic.keywords.length-6}</span>}</div><button className="catalog-link" onClick={()=>setTopic(topic)}>{snapshot.connections.filter(connection=>connection.topic_id===topic.id&&connection.enabled).length} source connections <AdminInspect kind="source" label="source connections"/></button></article>)}</div>
        </TabsContent>
        <TabsContent value="sources">
          <FullArticlesAdmin onSaved={saved}/>
          <SectionHeading title="Sources" actions={<Button onClick={()=>setSource(emptySource())}><Plus/>Add source</Button>}/>
          {captureError && <p className="settings-help" role="status">Capture rates could not be loaded.<ReportProblemButton fromError /></p>}
          <div className="catalog-grid">{snapshot.sources.map(source=><article className={`catalog-card ${!source.enabled ? "catalog-paused" : ""}`} key={source.id}><div className="catalog-card-top"><span className="source-kind">{sourceKindLabel(source.kind)}</span><span>{source.enabled ? source.access==="paid" ? "Paid designation" : "Public source" : "Paused"}</span><Button variant="ghost" size="icon" aria-label={`Edit ${source.name} source`} title="Inspect and edit source" onClick={()=>setSource(source)}><AdminInspect kind="source"/></Button></div><h3>{source.kind==="bluesky"?<bdi>{source.name}</bdi>:source.name}</h3><a className="catalog-url" href={source.url} target="_blank" rel="noreferrer">{source.kind==="bluesky"?<bdi dir="ltr">{sourceAddressLabel(source)}</bdi>:source.url}<ArrowSquareOut/></a><div className="catalog-tags">{source.categories.map(category=><span key={category}>{category}</span>)}</div><SourceCaptureSummary value={captureStats.find(value=>value.source_id===source.id)} from={captureFrom}/><span className="catalog-footer">{snapshot.connections.filter(connection=>connection.source_id===source.id&&connection.enabled).length} topic connections</span></article>)}</div>

        </TabsContent>
        <TabsContent value="editions">
          <SectionHeading title="From story to show" actions={<span className="admin-live"><Clock/>{channel?.name}</span>}/>
          {current ? <section className="admin-panel edition-current"><div className="admin-panel-heading"><h2>Current queue</h2><span>{when(current.created_at)}</span></div><EditionRundown edition={current} openStory={id=>void open("story",id)}/></section> : <p className="page-empty">No station queue has been saved yet.</p>}
          <section className="admin-panel edition-history"><div className="admin-panel-heading"><h2>Saved station queues</h2><span>Latest 12 saved queues</span></div>{snapshot.editions.map(edition=><button key={edition.id} className="edition-history-row" title="Inspect saved queue" onClick={()=>void open("edition",edition.id)}><span><strong>{when(edition.created_at)}</strong><small>{edition.hosts.map(host=>host.name).join(" & ")} · {edition.items.length} conversations</small></span><span>{edition.id===snapshot.active_show_id ? "Queued" : "Saved"}</span><AdminInspect kind="edition" label="saved queue"/></button>)}</section>
        </TabsContent>
        </div>
      </Tabs>

    </>}
    <Dialog open={!!topic} onOpenChange={open=>{if(!open)setTopic(null);}}><DialogContent aria-describedby={undefined} className="source-dialog admin-editor"><DialogHeader><DialogTitle>{topic?.id ? `${topic.name} topic` : "Create a topic"}</DialogTitle></DialogHeader><div className="admin-dialog-body">{topic && <TopicEditor plain={watchFlow} key={topic.id||"new-topic"} topic={topic} sources={snapshot?.sources||[]} connections={snapshot?.connections||[]} current={snapshot?.topics.find(value=>value.id===topic.id)} onSaved={async value=>{setTopic(value);await saved();}} onConnectionsSaved={saved} onCancel={()=>setTopic(null)}/>}</div></DialogContent></Dialog>
    <Dialog open={!!source} onOpenChange={open=>{if(!open)setSource(null);}}><DialogContent aria-describedby={undefined} className="source-dialog admin-editor"><DialogHeader><DialogTitle>{source?.id ? <>{source.kind==="bluesky"?<bdi>{source.name}</bdi>:source.name} source</> : "Add a source"}</DialogTitle></DialogHeader><div className="admin-dialog-body">{source && <SourceEditor plain={watchFlow} key={source.id||"new-source"} source={source} current={snapshot?.sources.find(value=>value.id===source.id)} onSaved={async()=>{setSource(null);await saved();}} onCancel={()=>setSource(null)}/>}</div></DialogContent></Dialog>
    <Dialog open={detailOpen} onOpenChange={open=>{setDetailOpen(open);if(!open)detailRequest.current?.abort();}}><DialogContent aria-describedby={undefined} className="source-dialog admin-detail"><DialogHeader><DialogTitle>{detailTitle}</DialogTitle></DialogHeader><div className="admin-dialog-body">{detailBusy && <p role="status"><Loader />Loading details</p>}{detailError && <p className="voice-form-error" role="alert">The details could not be loaded. Try opening them again.<ReportProblemButton fromError /></p>}{detail && <PipelineDetail detail={detail} open={open} editions={snapshot?.editions||[]} activeShowId={snapshot?.active_show_id||""} channel={channel}/>}</div></DialogContent></Dialog>
  </section>;
}

function SourceCaptureSummary({value,from}:{value?:SourceCaptureStats;from:string}){
  if(!value)return null;
  const failure=value.most_common_failure?.replace(/^(transient|permanent)_/,"").replace(/^http_(\d+)$/,"HTTP $1").replaceAll("_"," ");
  const period=value.first_recorded_at && new Date(value.first_recorded_at)>new Date(from) ? `since ${new Intl.DateTimeFormat("en",{month:"short",day:"numeric"}).format(new Date(value.first_recorded_at))}` : value.first_recorded_at || value.attempted ? "7 days" : "";
  return <p className="source-capture-summary"><span>{period && `${period} · `}{value.attempted ? `${Math.round(value.acquired/value.attempted*100)}% captured (${value.acquired}/${value.attempted})` : "No capture attempts"}</span>{failure && <span>Most common failure: {failure}</span>}</p>;
}

export function TopicEditor({topic,sources,connections,current,onSaved,onConnectionsSaved,onCancel,plain=false}:{topic:Topic;sources:SourceConfig[];connections:Connection[];current?:Topic;onSaved:(value:Topic)=>Promise<void>;onConnectionsSaved:()=>Promise<void>;onCancel?:()=>void;plain?:boolean}){
  const { success, showSuccess } = useSaveFeedback();
  const [draft,setDraft]=useState(topic),[keywords,setKeywords]=useState(topic.keywords.join(", ")),[busy,setBusy]=useState(false),[error,setError]=useState(""),[conflict,setConflict]=useState(false);
  const [sourceID,setSourceID]=useState(""),[minutes,setMinutes]=useState(15),[connecting,setConnecting]=useState(false),[connectionError,setConnectionError]=useState("");
  const request=useRef<AbortController|null>(null);useEffect(()=>()=>request.current?.abort(),[]);
  const save=async()=>{setBusy(true);setError("");const controller=new AbortController();request.current=controller;try{const value=await api.saveTopic({...draft,keywords:terms(keywords)},controller.signal);if(controller.signal.aborted)return;if (!await showSuccess(controller.signal)) return;if(!controller.signal.aborted){setDraft(value);setConflict(false);await onSaved(value);}}catch(error){if(!controller.signal.aborted){setError(message(error));setConflict(error instanceof ApiError&&error.status===409);}}finally{if(!controller.signal.aborted)setBusy(false);}};
  const existing=connections.filter(connection=>connection.topic_id===draft.id);
  const minimum=sources.find(source=>source.id===sourceID)?.kind==="website" ? WEBSITE_MIN_INTERVAL_MINUTES : 1;
  const connect=async()=>{setConnecting(true);setConnectionError("");const controller=new AbortController();request.current=controller;try{await api.saveConnection({source_id:sourceID,topic_id:draft.id,version:0,interval_minutes:minutes,enabled:true},controller.signal);if(controller.signal.aborted)return;setSourceID("");await onConnectionsSaved();}catch(error){if(!controller.signal.aborted)setConnectionError(message(error));}finally{if(!controller.signal.aborted)setConnecting(false);}};
  return <><form className="station-form catalog-editor" onSubmit={event=>{event.preventDefault();void save();}}>
    <label className="form-field">Topic name<Input required maxLength={60} value={draft.name} disabled={busy} onChange={event=>setDraft(value=>({...value,name:event.target.value}))}/></label>
    <div className="form-field"><label htmlFor="topic-description">Description</label><Textarea id="topic-description" maxLength={500} value={draft.description} disabled={busy} onChange={event=>setDraft(value=>({...value,description:event.target.value}))}/></div>
    <div className="form-field"><label htmlFor="topic-keywords">Keywords</label><Input id="topic-keywords" aria-describedby="topic-keywords-help" value={keywords} disabled={busy} onChange={event=>setKeywords(event.target.value)} placeholder={plain ? "chip, research, computing" : "chip, gpu, compute"}/><p className="settings-help" id="topic-keywords-help">Separate keywords with commas; a blank list accepts every item from connected feeds.</p></div>
    <label className="form-choice"><input type="checkbox" checked={draft.enabled} disabled={busy} onChange={event=>setDraft(value=>({...value,enabled:event.target.checked}))}/>Active topic</label>
    <StationFormActions success={success} error={plain && error ? pipelineExplanation(error,"The topic could not be saved. Review its settings and try again.") : error} status={busy?"Saving topic…":""}>{conflict && current && <Button type="button" variant="outline" disabled={busy} onClick={async()=>{setBusy(true);try{const latest=(await api.topics()).find(topic=>topic.id===draft.id);if(latest){setDraft(latest);setKeywords(latest.keywords.join(", "));setError("");setConflict(false);}}catch(error){setError(message(error));}finally{setBusy(false);}}}>Reload saved topic</Button>}{onCancel&&<Button type="button" variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button>}<Button disabled={busy||conflict||!draft.name.trim()}>{busy && <Loader />}Save topic</Button></StationFormActions>
  </form>
  <section className="connection-editor" aria-label={plain ? "Sources for this topic" : "Topic source connections"}><h3>{plain ? "Sources for this topic" : "Source connections"}</h3>
    {!draft.id ? <p className="page-empty">Save the topic before connecting sources.</p> : <>
      {existing.map(connection=><ConnectionEditor plain={plain} key={`${connection.source_id}-${connection.version}`} connection={connection} source={sources.find(source=>source.id===connection.source_id)} onSaved={onConnectionsSaved}/>)}
      <form className="station-form new-connection" onSubmit={event=>{event.preventDefault();void connect();}}><div className="form-field"><label htmlFor="connection-source">Connect a source</label><Select value={sourceID} onValueChange={id=>{setSourceID(id);if(sources.find(source=>source.id===id)?.kind==="website")setMinutes(value=>Math.max(value,WEBSITE_MIN_INTERVAL_MINUTES));}} disabled={connecting}><SelectTrigger id="connection-source" aria-label="Connect a source"><SelectValue placeholder="Choose a source"/></SelectTrigger><SelectContent>{sources.filter(source=>!existing.some(connection=>connection.source_id===source.id)).map(source=><SelectItem key={source.id} value={source.id}>{source.name}</SelectItem>)}</SelectContent></Select></div><label className="form-field">Every (minutes)<Input type="number" value={minutes||""} min={minimum} max={10080} step={1} disabled={connecting} onChange={event=>setMinutes(Number(event.target.value))}/></label><StationFormActions error={plain && connectionError ? pipelineExplanation(connectionError,"The source could not be connected. Review its settings and try again.") : connectionError} status={connecting?"Connecting source…":""}><Button type="button" variant="ghost" disabled={connecting||!sourceID&&minutes===15} onClick={()=>{setSourceID("");setMinutes(15);setConnectionError("");}}>Cancel</Button><Button disabled={!sourceID||connecting||!Number.isInteger(minutes)||minutes<minimum||minutes>10080}>{connecting && <Loader />}<Plus/>Connect</Button></StationFormActions></form>
    </>}
  </section></>;
}
function ConnectionEditor({connection,source,onSaved,plain=false}:{connection:Connection;source?:SourceConfig;onSaved:()=>Promise<void>;plain?:boolean}){
  const { success, showSuccess } = useSaveFeedback();
  const [minutes,setMinutes]=useState(connection.interval_minutes),[enabled,setEnabled]=useState(connection.enabled),[busy,setBusy]=useState(false),[error,setError]=useState("");
  const controller=useRef<AbortController|null>(null);useEffect(()=>()=>controller.current?.abort(),[]);
  const dirty=minutes!==connection.interval_minutes||enabled!==connection.enabled;
  const minimum=source?.kind==="website" ? WEBSITE_MIN_INTERVAL_MINUTES : 1;
  const save=async()=>{const request=new AbortController();controller.current=request;setBusy(true);setError("");try{await api.saveConnection({...connection,interval_minutes:minutes,enabled},request.signal);if(!request.signal.aborted){if (!await showSuccess(request.signal)) return;if(!request.signal.aborted)await onSaved();}}catch(error){if(!request.signal.aborted)setError(message(error));}finally{if(!request.signal.aborted)setBusy(false);}};
  return <form className="station-form connection-row" onSubmit={event=>{event.preventDefault();void save();}}><div><label className="form-choice"><input type="checkbox" checked={enabled} disabled={busy} onChange={event=>setEnabled(event.target.checked)}/>{source?.name || "Source"}</label><small>Last success: {when(connection.last_success)}<br/>{connection.next_due ? `Next due: ${when(connection.next_due)}` : "Ready for its first check"}</small>{connection.error && <span className="pipeline-error-text">{plain ? `Source check did not finish: ${sourceFailure(connection.error)}.` : connection.error}</span>}</div><label className="form-field">Every (minutes)<Input aria-label={`${source?.name} ${plain ? "source check" : "fetch"} interval (minutes)`} type="number" value={minutes||""} min={minimum} max={10080} step={1} disabled={busy} onChange={event=>setMinutes(Number(event.target.value))}/></label><StationFormActions success={success} error={plain && error ? pipelineExplanation(error,"The schedule could not be saved. Review its settings and try again.") : error} status={busy?"Saving interval…":dirty?"Unsaved changes":"All changes saved."}><Button type="button" variant="ghost" disabled={busy||!dirty} onClick={()=>{setMinutes(connection.interval_minutes);setEnabled(connection.enabled);setError("");}}>Cancel</Button><Button disabled={busy||!dirty||!Number.isInteger(minutes)||minutes<minimum||minutes>10080}>{busy && <Loader />}Save interval</Button></StationFormActions></form>;
}
export function SourceEditor({source,current,onSaved,owned=false,onCancel,plain=false}:{source:SourceConfig;current?:SourceConfig;onSaved:(value:SourceConfig)=>Promise<void>;owned?:boolean;onCancel?:()=>void;plain?:boolean}){
  const { success, showSuccess } = useSaveFeedback();
  const [draft,setDraft]=useState(source),[categories,setCategories]=useState(source.categories.join(", ")),[busy,setBusy]=useState(false),[error,setError]=useState(""),[conflict,setConflict]=useState(false);
  const [verified,setVerified]=useState<{url:string;kind:SourceConfig["kind"];pattern:string}|null>(null);
  const nameEdited=useRef(!!source.name);
  const previewed=!!verified&&verified.url===draft.url&&verified.kind===draft.kind&&verified.pattern===(draft.website?.link_pattern||"");
  const [defaults,setDefaults]=useState<FullArticleDefaults & {url:string}>({url:source.url||"",allowed_hosts:source.kind==="bluesky"?[]:feedHost(source.url||""),permission_note:""});
  const [defaultsError,setDefaultsError]=useState("");
  const hostsEdited=useRef(!!source.fuller_evidence?.allowed_hosts.length);
  const previewHostsURL=useRef("");
  const request=useRef<AbortController|null>(null);useEffect(()=>()=>request.current?.abort(),[]);
  const enabled=!!draft.fuller_evidence?.enabled;
  useEffect(()=>{
    if(previewHostsURL.current!==draft.url)previewHostsURL.current="";setDefaultsError("");
    // Suggest hosts only once full articles are on: opening an editor must not fetch the feed.
    if(owned||draft.kind==="website"||!enabled||!draft.url||!feedHost(draft.url).length)return;
    const controller=new AbortController(),url=draft.url;
    const timer=setTimeout(()=>void fullArticleAPI.defaults(url,draft.id,controller.signal).then(next=>{
      if(controller.signal.aborted)return;
      setDefaults(value=>({...next,url,allowed_hosts:previewHostsURL.current===url?value.allowed_hosts:next.allowed_hosts}));setDefaultsError("");
      if(!hostsEdited.current&&previewHostsURL.current!==url)setDraft(value=>value.fuller_evidence?.enabled?{...value,fuller_evidence:{...value.fuller_evidence,allowed_hosts:next.allowed_hosts}}:value);
    }).catch(()=>{if(!controller.signal.aborted)setDefaultsError("Recent article hosts could not be loaded. Preview the source or edit the suggested host before saving.");}),250);
    return()=>{clearTimeout(timer);controller.abort();};
  },[owned,enabled,draft.url,draft.id,draft.kind]);
  const suggested=defaults.url===draft.url?defaults.allowed_hosts:draft.kind==="bluesky"?[]:feedHost(draft.url||"");
  const publisherTooLong=new TextEncoder().encode(draft.publisher?.trim()||"").length>SOURCE_PUBLISHER_MAX_BYTES;
  const articleHosts=draft.fuller_evidence?.allowed_hosts||[];
  const invalidArticleHosts=enabled&&(draft.kind==="bluesky"&&!articleHosts.length||articleHosts.length>SOURCE_ARTICLE_HOST_LIMIT||articleHosts.some(host=>!host.trim()));
  const suggestHosts=(hosts:string[],url=draft.url||"")=>{
    previewHostsURL.current=url;
    setDefaults(value=>({...value,url,allowed_hosts:hosts}));
    if(!hostsEdited.current)setDraft(value=>value.fuller_evidence?.enabled?{...value,fuller_evidence:{...value.fuller_evidence,allowed_hosts:hosts}}:value);
  };
  const save=async()=>{
    if(!source.id&&!previewed||publisherTooLong||invalidArticleHosts)return;
    setBusy(true);setError("");const controller=new AbortController();request.current=controller;
    try{
      // Resolve untouched suggestions at save time even if their display read is still pending.
      const deriveHosts=!owned&&draft.kind!=="website"&&draft.fuller_evidence?.enabled&&!hostsEdited.current&&previewHostsURL.current!==draft.url;
      const fuller_evidence=deriveHosts?{...draft.fuller_evidence!,allowed_hosts:[]}:draft.fuller_evidence;
      const value=await (owned?api.saveOwnedSource:api.saveSource)({...draft,fuller_evidence,categories:terms(categories)},controller.signal);
      if(!controller.signal.aborted){if(!await showSuccess(controller.signal))return;if(!controller.signal.aborted)await onSaved(value);}
    }catch(error){if(!controller.signal.aborted){setError(message(error));setConflict(error instanceof ApiError&&error.status===409);}}
    finally{if(!controller.signal.aborted)setBusy(false);}
  };
  return <form className="station-form catalog-editor" onSubmit={event=>{event.preventDefault();void save();}}>
    <SourcePreview url={draft.url||""} kind={draft.kind} website={draft.website} bluesky={draft.bluesky} creating={!source.id} admin={!owned} allowedHosts={draft.fuller_evidence?.allowed_hosts.length?draft.fuller_evidence.allowed_hosts:suggested} customHosts={hostsEdited.current} disabled={busy} onAddressChange={url=>{setVerified(null);setDraft(value=>({...value,url}));}} onPatternChange={link_pattern=>{setVerified(null);setDraft(value=>({...value,website:{link_pattern}}));}} onPending={()=>setVerified(null)} onFound={value=>{setDraft(draft=>({...draft,url:value.url,kind:value.kind,website:value.kind==="website"?value.website:undefined,bluesky:value.kind==="bluesky"?value.bluesky:undefined,access:value.kind!=="rss"?"public":draft.access,name:nameEdited.current?draft.name:value.name}));setVerified({url:value.url,kind:value.kind,pattern:value.website?.link_pattern||""});suggestHosts(value.allowed_hosts??(value.kind==="bluesky"?linkedArticleHosts(value.items.map(item=>item.linked_url||"")):feedHost(value.url)),value.url);}}/>
    <label className="form-field">Source name<Input required value={draft.name} disabled={busy} onChange={event=>{nameEdited.current=true;setDraft(value=>({...value,name:event.target.value}));}}/></label>
    <div className="form-field"><label htmlFor="source-publisher">Publisher identity (optional)</label><Input id="source-publisher" value={draft.publisher??""} disabled={busy} maxLength={SOURCE_PUBLISHER_MAX_BYTES} placeholder={draft.name||"Use the source name"} aria-invalid={publisherTooLong||undefined} aria-describedby="source-publisher-help" onChange={event=>setDraft(value=>({...value,publisher:event.target.value}))}/><p className="settings-help" id="source-publisher-help">{publisherTooLong?"Publisher identity is too long. Use a shorter name.":"Leave blank to use the source name. Use the same publisher for its feed and Bluesky account so Rill recognizes one outlet."}</p></div>
    <div className="form-field"><label htmlFor="source-categories">Category tags</label><Input id="source-categories" aria-describedby="source-categories-help" value={categories} disabled={busy} onChange={event=>setCategories(event.target.value)} placeholder="Technology, Research"/><p className="settings-help" id="source-categories-help">Separate tags with commas.</p></div>
    {owned?<p className="settings-help">Use a source that works without sign-in; only published stories share its text.</p>:<div className="form-field"><label htmlFor="source-access">Access designation</label><Select value={draft.access} disabled={busy||draft.kind!=="rss"} onValueChange={value=>setDraft(draft=>({...draft,access:value as SourceConfig["access"]}))}><SelectTrigger id="source-access" aria-label="Access designation"><SelectValue/></SelectTrigger><SelectContent><SelectItem value="public">Public</SelectItem><SelectItem value="paid">Paid</SelectItem></SelectContent></Select></div>}
    {!owned&&draft.access==="paid" && <p className="settings-help">Authenticated feeds are unavailable.</p>}
    <FullerEvidenceFields value={draft.fuller_evidence} disabled={busy} website={draft.kind==="website"} bluesky={draft.kind==="bluesky"} defaultHosts={suggested} defaultNote={defaults.permission_note} onHostsEdited={()=>{hostsEdited.current=true;}} onChange={value=>setDraft(draft=>({...draft,fuller_evidence:value}))}/>
    {defaultsError&&<p className="settings-help">{defaultsError}</p>}
    <label className="form-choice"><input type="checkbox" checked={draft.enabled} disabled={busy} onChange={event=>setDraft(value=>({...value,enabled:event.target.checked}))}/>Active source</label>
    <StationFormActions success={success} error={plain && error ? pipelineExplanation(error,"The source could not be saved. Review its settings and try again.") : error} status={busy?"Saving source…":""}>
      {conflict && current && <Button type="button" variant="outline" disabled={busy} onClick={async()=>{const controller=new AbortController();request.current=controller;setBusy(true);try{const latest=(owned?await api.sources(controller.signal):(await api.pipeline(controller.signal)).sources).find(source=>source.id===draft.id);if(latest&&!controller.signal.aborted){hostsEdited.current=!!latest.fuller_evidence?.allowed_hosts.length;setDraft(latest);setCategories(latest.categories.join(", "));setError("");setConflict(false);}}catch(error){if(!controller.signal.aborted)setError(message(error));}finally{if(!controller.signal.aborted)setBusy(false);}}}>Reload saved source</Button>}
      {onCancel&&<Button type="button" variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button>}
      <Button disabled={busy||conflict||publisherTooLong||invalidArticleHosts||!draft.name.trim()||!draft.url?.trim()||!source.id&&!previewed}>{busy && <Loader />}Save source</Button>
    </StationFormActions>
  </form>;
}

function EditionRundown({edition,openStory}:{edition:Show;openStory:(id:string)=>void}){return <ol className="edition-rundown">{edition.items.map(item=><li key={item.position}><span className="edition-position">{String(item.position+1).padStart(2,"0")}</span><div><button title="Inspect this story" onClick={()=>openStory(item.story_id)}><strong>{item.title}</strong><AdminInspect kind="story"/></button><small className={`edition-mode ${item.mode}`}>{item.mode==="new" ? "First conversation" : item.mode==="update" ? "Story update" : "Saved conversation"}</small>{item.selection && <><p>{item.selection.reasons.map(reason=>pipelineExplanation(reason,"Selected for this queue.")).join(" · ")}</p><details><summary><AdminInspect kind="ranking" label="selection reasons"/>Why this story was chosen</summary><dl className="admin-score">{Object.entries(item.selection.score).map(([label,score])=><div key={label}><dt>{({importance:"Story importance",relevance:"Topic match",freshness:"Reporting age",coverage:"Variety of outlets",mode:"New or updated story",source_preference:"Outlet preference",diversity_penalty:"Variety of topics and outlets",total:"Total priority"} as Record<string,string>)[label]||"Other priority"}</dt><dd>{score.toFixed(2)}</dd></div>)}</dl></details></>}{!!item.bridge_after.length && <details><summary><AdminInspect kind="handoff" label="link to the next story"/>Link to the next story</summary><p>{item.bridge_after.map(turn=>turn.text).join(" ")}</p></details>}</div></li>)}</ol>}
function PipelineDetail({detail,open,editions,activeShowId,channel}:{detail:Detail;open:(kind:Detail["kind"],id:string|number)=>Promise<void>;editions:Show[];activeShowId:string;channel:Channel|null}){
  if(detail.kind==="fetch") {
    const {run,reports}=detail.value;
    const outcome = ({success:"Checked",error:"Could not be checked",running:"Checking",fetching:"Checking",stale:"Settings changed during the check"} as Record<string,string>)[run.status] || "Check ended";
    return <div className="pipeline-detail"><dl><div><dt>Outcome</dt><dd>{outcome}</dd></div><div><dt>Started</dt><dd>{when(run.started_at)}</dd></div><div><dt>Finished</dt><dd>{when(run.finished_at)}</dd></div><div><dt>Source settings used</dt><dd>{run.source_snapshot?.name} · <a href={run.source_snapshot?.url} target="_blank" rel="noreferrer">Source address</a></dd></div><div><dt>Topics checked</dt><dd>{run.topic_ids.length}</dd></div></dl>
      <p className="settings-help">Items skipped for missing or unreadable dates: {run.dropped_dates ?? "Not recorded"}.</p>
      {run.error && <p className="voice-form-error">Source check did not finish: {sourceFailure(run.error)}.<ReportProblemButton fromError /></p>}
      <h3>Articles found in this check</h3>{reports.map(({report,version,story_id})=><article className="detail-report" key={report.id}><button title="Read article history" onClick={()=>void open("report",report.id)}><strong>{report.title}</strong><AdminInspect kind="report" label="article"/></button><small>{report.publisher} · Article update {version} · {when(report.published_at)}</small><p>{report.excerpt}</p>{story_id && <button className="detail-link" onClick={()=>void open("story",story_id)}>Follow the story <AdminInspect kind="story"/></button>}</article>)}
      {!reports.length && <p className="page-empty">No readable articles were saved from this check.</p>}
    </div>;
  }
  if(detail.kind==="report") {
    const value=detail.value;
    return <div className="pipeline-detail"><a className="detail-link" href={value.report.url} target="_blank" rel="noreferrer">Open original article <ArrowSquareOut/></a><p className="settings-help">Found through {value.sources.map(source=>source.name).join(", ")||"a manual import"}. Topics: {value.topics.map(topic=>topic.name).join(", ")||"none"}.</p>{value.story_id && <Button variant="outline" onClick={()=>void open("story",value.story_id!)}>Follow the story <AdminInspect kind="story"/></Button>}{value.matching && <p className="settings-help" role="status">{value.matching.status === "deferred" ? "Waiting to match this article to a story. It will be tried at a later source check." : value.matching.status === "matched" ? "Matched to an existing story." : value.matching.status === "retained" ? "Kept in its current story to preserve saved conversations and history." : value.matching.status === "pending" ? "Story matching is in progress." : "Story matching kept this article separate."}</p>}<h3>Article updates</h3>{value.versions.map(version=><article className="detail-revision" key={version.version}><span className="admin-eyebrow">Update {version.version} · {when(version.report.retrieved_at)}</span><h4>{version.report.title}</h4><p>{version.report.excerpt||"No excerpt supplied."}</p><FullerEvidenceReadback value={version.report.fuller_evidence} plain/></article>)}</div>;
  }
  if(detail.kind==="story")return <StoryTrace detail={detail.value} editions={editions} activeShowId={activeShowId} channel={channel} open={(kind,id)=>void open(kind,id)}/>;
  return <div className="pipeline-detail"><p className="settings-help">Created {when(detail.value.created_at)} · {detail.value.hosts.map(host=>host.name).join(" & ")}</p><EditionRundown edition={detail.value} openStory={id=>void open("story",id)}/></div>;
}
