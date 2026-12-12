import { ReportProblemButton } from "@/components/listener-reporter";
import { lazy, Suspense, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { Link, NavLink, useViewTransitionState } from "react-router";
import { ArrowLeft, ArrowRight, Broadcast, LockSimple, MagnifyingGlass, PencilSimple, Plus, X } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { PlayPauseIcon } from "@/components/play-pause-icon";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { StationFormActions, useSaveFeedback } from "@/components/station-form-actions";
import { SuccessIcon } from "@/components/success-icon";
import { Badge } from "@/components/ui/badge";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ShareLink } from "@/components/share-link";
import { FavoriteToggle } from "@/components/favorite-toggle";
import { OwnerInsights } from "@/components/owner-insights";
import { OwnedSources } from "@/components/owned-sources";
import { useSourceActivity } from "@/hooks/use-source-activity";
import { sourceKindLabel } from "@/lib/sources";
import { toneFor } from "@/lib/tone";
import { VoiceSettings } from "@/components/voice-settings";
import { PlayerStyleSettings } from "@/components/player-style-settings";
import { PLAYER_STYLES_ENABLED } from "@/lib/player-styles";
import { TransitionSoundSettings } from "@/components/transition-sound-settings";
import { StationBriefSettings } from "@/components/station-brief-settings";
import { PageHeader, SectionHeading } from "@/components/page-header";
import { api, ApiError, listenerID, type Channel, type CreateStation, type Segment, type SourceConfig, type StationOptions, type Topic } from "@/lib/api";
import { accountAuthority } from "@/lib/session";
import { hasCapability } from "@/lib/access";
import { stationPath, studioPath } from "@/lib/share-links";
import { useReducedMotion } from "@/lib/motion";
import type { OnboardingController } from "@/hooks/use-onboarding";
import { useSlidingMarker, useTabContentMotion } from "@/hooks/use-tab-motion";
import type { CreationChoices } from "@/lib/onboarding-api";
import "./onboarding.css";

const AssistantDraftStarter = lazy(() => import("@/components/station-assistant").then(module=>({default:module.AssistantDraftStarter})));
const StationAssistant = lazy(() => import("@/components/station-assistant").then(module=>({default:module.StationAssistant})));
const CurationSettingsForm = lazy(() => import("@/components/curation-settings").then(module=>({default:module.CurationSettingsForm})));
const ProductionBudgetControl = lazy(() => import("@/components/production-budget").then(module=>({default:module.ProductionBudgetControl})));
const ProducerPreview = lazy(() => import("@/components/producer-preview").then(module=>({default:module.ProducerPreview})));
const TopicEditor = lazy(() => import("@/components/admin-studio").then(module=>({default:module.TopicEditor})));
const SourceEditor = lazy(() => import("@/components/admin-studio").then(module=>({default:module.SourceEditor})));
const CreatorWorkspace = lazy(() => import("@/components/creator-workspace").then(module=>({default:module.CreatorWorkspace})));
const StationPublications = lazy(() => import("@/components/creator-publications").then(module=>({default:module.StationPublications})));
const emptyTopic: Topic = {id:"",version:0,name:"",description:"",keywords:[],enabled:true};
const emptySource: SourceConfig = {id:"",version:0,name:"",url:"",kind:"rss",categories:[],access:"public",enabled:true};
const message = (error:unknown)=>error instanceof Error ? error.message : "Please try again.";
export const stationCategory = (station:Channel) => station.category || (station.owned || station.owner_id===listenerID() ? "my" : station.visibility==="community" ? "community" : "public");
const categoryName = {public:"Public",my:"My station",community:"Community"};
const stationTopics = (station:Channel,topics:Topic[]) => station.topic_ids?.length ? topics.filter(topic=>station.topic_ids!.includes(topic.id)).map(topic=>topic.name) : station.labels;

function StationArtwork({id}:{id:string}) {
  return <><span className="station-art-wave" aria-hidden="true">{Array.from({length:23},(_,i)=><i key={i} style={{height:`${16+((i*17+id.length*11)%53)}%`}}/>)}</span><Broadcast size={22} aria-hidden="true"/></>;
}

function StationCard({station,topics,currentId,favorite,onFavorite,directoryTransition,still}:{station:Channel;topics:Topic[];currentId?:string;favorite:boolean;onFavorite:()=>void;directoryTransition:boolean;still:boolean}) {
  const stationTransition=useViewTransitionState(`${stationPath(station.id)}/*`);
  const moving=directoryTransition&&stationTransition&&!still;
  const card=useRef<HTMLElement>(null);
  // A returning card must be inside the directory's scroller before its snapshot.
  useLayoutEffect(()=>{if(moving)card.current?.scrollIntoView({block:"nearest",behavior:"instant"});},[]);
  return <article className="station-card" data-tone={toneFor(station.id)} ref={card}>
    <Link className="station-card-art" to={stationPath(station.id)} viewTransition={!still} style={{viewTransitionName:moving?"station-art":undefined}} aria-label={`Open ${station.name}`}><StationArtwork id={station.id}/></Link>
    <div className="station-card-copy"><div className="station-card-meta"><span>{categoryName[stationCategory(station)]}</span>{station.visibility==="private" && <LockSimple aria-label="Private station"/>}{currentId===station.id && <span className="station-current">Selected</span>}</div><Link className="station-card-title" to={stationPath(station.id)} viewTransition={!still}><h2 style={{viewTransitionName:moving?"station-title":undefined}}>{station.name}</h2></Link><p>{station.description || "A station shaped around your interests."}</p><div className="station-topic-tags">{stationTopics(station,topics).slice(0,3).map(name=><Badge key={name} variant="secondary">{name}</Badge>)}</div><div className="station-card-hosts">{station.hosts.map(host=>host.name).join(" & ")}</div></div>
    <div className="station-card-actions"><Button variant="ghost" asChild><Link to={stationPath(station.id)} viewTransition={!still}>Open station<ArrowRight/></Link></Button><FavoriteToggle name={station.name} favorite={favorite} onToggle={onFavorite}/></div>
  </article>;
}

export type StationView = "about" | "stories" | "studio";
/** What the listener's current station is doing, so its page offers the matching action. */
export type StationAir = "playing" | "paused" | "preparing" | "waiting";
type StudioSection = { id: "assistant" | "drafts" | "details" | "brief" | "style" | "sound" | "hosts" | "sources" | "rules" | "budget" | "audience"; label: string };

/** Studio sections a station offers, in order; the first is the Studio landing section. */
function studioSections(station: Channel, can: { analytics: boolean }): StudioSection[] {
  const owner = !!station.owned && !!station.can_edit;
  const sections: (StudioSection | false)[] = [
    owner && station.publication_mode === "manual" && { id: "drafts", label: "Drafts" },
    owner && station.publication_mode === "manual" && { id: "assistant", label: "Assistant" },
    station.can_edit === true && { id: "hosts", label: "Hosts & voices" },
    station.can_edit === true && { id: "sources", label: "Sources" },
    station.can_edit === true && { id: "rules", label: "Selection rules" },
    station.can_edit === true && { id: "brief", label: "Brief & writing" },
    owner && { id: "details", label: "Details" },
    PLAYER_STYLES_ENABLED && station.can_edit === true && { id: "style", label: "Player style" },
    station.can_edit === true && { id: "sound", label: "Between stories" },
    station.can_edit === true && { id: "budget", label: "Usage limit" },
    owner && can.analytics && { id: "audience", label: "Audience" },
  ];
  return sections.filter((section): section is StudioSection => !!section);
}

/** Publisher priorities are keyed by the publisher named on each report, not by feed name. */
function useStationPublishers(station: Channel) {
  const [publishers, setPublishers] = useState<string[]>([]);
  useEffect(() => {
    const controller = new AbortController();
    const saved = station.curation?.sources?.map(source => source.publisher) || [];
    setPublishers(Array.from(new Set(saved)).sort());
    void api.stories(controller.signal, station.id).then(stories => {
      if (!controller.signal.aborted) setPublishers(Array.from(new Set([...saved, ...stories.flatMap(story => story.sources.map(source => source.publisher))])).sort());
    }).catch(() => { /* Saved priorities remain editable without current reporting. */ });
    return () => controller.abort();
  }, [station.id, station.settings_version]);
  return publishers;
}

type Props = {
  onboarding:OnboardingController;
  channels:Channel[]; topics:Topic[]; selectedId:string|null; view:StationView; section?:string; currentId?:string; initialPublication?:string;
  onNavigate:(path:string)=>void; onSaved:(station:Channel)=>void;
  onListen:(station:Channel)=>Promise<void>; onCatalogSaved:()=>Promise<void>;
  onPlayPublication:(segment:Segment,stationId?:string)=>Promise<void>;
  favorites:string[]; onFavorite:(id:string)=>Promise<unknown>; isPlaying:boolean; onPreviewStart:()=>void;
  air?:StationAir; onToggle:()=>void; volume:number;
};
export function StationWorkspace({onboarding,channels,topics,selectedId,view,section,currentId,initialPublication,onNavigate,onSaved,onListen,onCatalogSaved,onPlayPublication,favorites,onFavorite,isPlaying,onPreviewStart,air,onToggle,volume}:Props) {
  const still=useReducedMotion();
  const directoryTransition=useViewTransitionState("/stations");
  const stationTransition=useViewTransitionState(`${stationPath(selectedId||"")}/*`);
  const moving=directoryTransition&&stationTransition&&!still;
  const [query,setQuery]=useState("");
  const [category,setCategory]=useState("all");
  const [topicID,setTopicID]=useState("");
  const [creating,setCreating]=useState(false);
  const [assistantCreate,setAssistantCreate]=useState(false);
  const [guidedCreate,setGuidedCreate]=useState(false);
  const [createBusy,setCreateBusy]=useState(false);
  const [options,setOptions]=useState<StationOptions|null>(null);
  const [loading,setLoading]=useState(false);
  const [error,setError]=useState("");
  const [favoriteError,setFavoriteError]=useState("");
  const [starting,setStarting]=useState(false);
  const setupDraft=useRef<CreateStation|null>(null);
  const createdFirst=useRef<Channel|null>(null);
  const station=channels.find(item=>item.id===selectedId);
  const session=accountAuthority().session;
  const invited=session.mode==="invited";
  const canCreate=hasCapability(session,"create_stations"),canHosts=hasCapability(session,"host_controls"),canAnalytics=hasCapability(session,"owner_analytics");
  const canCatalogEdit=options?.can_catalog_edit ?? (session.mode==="local" || session.principal.role==="admin");
  const progress=onboarding.data?.creation;
  const optionsID=station?.id || channels[0]?.id;
  const refreshOptions=async()=>{if(optionsID){const next=await api.stationOptions(optionsID);setOptions(next);}await onCatalogSaved();};
  useEffect(()=>{setError("");},[selectedId]);
  useEffect(()=>{
    if(!optionsID)return;
    const controller=new AbortController();setLoading(true);setOptions(null);setError("");
    void api.stationOptions(optionsID,controller.signal).then(value=>{if(!controller.signal.aborted)setOptions(value);}).catch(error=>{if(!controller.signal.aborted)setError(message(error));}).finally(()=>{if(!controller.signal.aborted)setLoading(false);});
    return()=>controller.abort();
  },[optionsID]);
  const favorite=async(id:string)=>{setFavoriteError("");try{await onFavorite(id);}catch(error){setFavoriteError(message(error));}};
  const listen=async()=>{if(!station)return;setStarting(true);setError("");try{await onListen(station);}catch(error){setError(message(error));}finally{setStarting(false);}};
  const openStudio=(value:Channel,studioSection?:StudioSection["id"])=>onNavigate(studioPath(value.id,studioSection));
  const openCreate=()=>{
    if(!canCreate)return;
    if(progress?.status==="in_progress"){
      const existing=createdFirst.current||channels.find(value=>value.id===progress.choices.station_id&&value.owned);
      if(existing){openStudio(existing,"drafts");return;}
    }
    const guided=progress?.status==="not_started"||progress?.status==="in_progress";
    setAssistantCreate(false);setGuidedCreate(guided);setCreating(true);
    if(guided&&progress?.status==="not_started")void onboarding.change("creation",{action:"start"}).catch(()=>{});
  };
  const resumeSetup=async()=>{
    if(!canCreate||!progress)return;
    const value=await onboarding.change("creation",{action:"resume"});if(!value)return;
    const existing=createdFirst.current||channels.find(station=>station.id===value.creation.choices.station_id&&station.owned);
    if(existing)openStudio(existing,"drafts");else{setGuidedCreate(true);setCreating(true);}
  };
  const choicesFor=(draft:CreateStation):CreationChoices=>({...onboarding.data!.creation.choices,purpose:draft.description,name:draft.name,visibility:draft.visibility,source_mode:draft.source_mode==="catalog"?"catalog":"original_only",topic_ids:draft.topic_ids,source_ids:draft.source_ids});
  const closeCreate=async(afterSave?:()=>Promise<boolean>)=>{
    if(guidedCreate&&progress){
      if(setupDraft.current&&canCreate){const saved=await onboarding.change("creation",{action:"save",creation:choicesFor(setupDraft.current)});if(!saved)return;}
      const value=await onboarding.change("creation",{action:"dismiss"});if(!value)return;
    }
    if(afterSave&&!await afterSave())return;
    setCreating(false);
  };
  const created=async(value:Channel,draft:CreateStation,assisted=false)=>{
    onSaved(value);setCreating(false);
    if(guidedCreate&&progress){createdFirst.current=value;openStudio(value,assisted?"assistant":"drafts");try{await onboarding.change("creation",{action:"save",step:4,creation:{...choicesFor(draft),hosts:value.hosts,station_id:value.id,draft_id:""}});}catch(error){setError(message(error));}}
    else onNavigate(assisted?studioPath(value.id,"assistant"):stationPath(value.id));
  };
  const firstDraft=async(id:string,complete=false)=>{
    if(!station||!progress||progress.status!=="in_progress"||!canCreate)return;
    const setupID=progress.choices.station_id||createdFirst.current?.id;
    if(!setupID||setupID!==station.id)return;
    await onboarding.change("creation",{action:complete?"complete":"save",step:4,creation:{...progress.choices,station_id:station.id,draft_id:id,hosts:station.hosts}});
  };
  const filtered=channels.filter(station=>{
    const names=stationTopics(station,topics);
    return (category==="all"||stationCategory(station)===category) && (!topicID||station.topic_ids?.includes(topicID)||station.labels.includes(topics.find(topic=>topic.id===topicID)?.name||"")) && `${station.name} ${station.description} ${names.join(" ")} ${station.hosts.map(host=>host.name).join(" ")}`.toLowerCase().includes(query.trim().toLowerCase());
  });
  const manual=station?.publication_mode==="manual";
  const sections=station?studioSections(station,{analytics:canAnalytics}):[];
  const studio=view==="studio" && sections.length>0;
  const active=sections.find(value=>value.id===section)||sections[0];
  const tabs=station?[{id:"about",label:"About",to:stationPath(station.id),end:true},...(manual?[{id:"stories",label:"Stories",to:`${stationPath(station.id)}/stories`,end:true}]:[]),...(sections.length?[{id:"studio",label:"Studio",to:studioPath(station.id),end:false}]:[])]:[];
  const shown=studio?"studio":view==="stories"&&manual?"stories":"about";
  const page=useRef<HTMLDivElement>(null),tabBar=useRef<HTMLElement>(null),tabPanel=useRef<HTMLDivElement>(null),sectionBar=useRef<HTMLElement>(null),sectionPanel=useRef<HTMLDivElement>(null);
  useSlidingMarker(tabBar,shown);
  useSlidingMarker(sectionBar,active?.id||"");
  useTabContentMotion(tabPanel,page,{tab:shown,index:tabs.findIndex(tab=>tab.id===shown),axis:"x"});
  useTabContentMotion(sectionPanel,page,{tab:active?.id||"",index:active?sections.indexOf(active):-1,axis:"y"});
  const notes=<>
    {onboarding.error.creation&&<div className="onboarding-error" role="alert"><p>{onboarding.error.creation}</p><Button variant="outline" onClick={()=>void onboarding.refresh()}>Reload saved setup</Button><ReportProblemButton fromError /></div>}
    {station?.owned&&!canCreate&&<p className="plan-access-note">Your station, publications and private drafts remain available. Creator or Studio access is required for new creation and production.</p>}
    {error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}{favoriteError && <p className="voice-form-error" role="alert">{favoriteError}<ReportProblemButton fromError /></p>}
  </>;
  const createDialog=<Dialog open={creating} onOpenChange={open=>{if(open)setCreating(true);else if(!createBusy&&!onboarding.saving.creation)void closeCreate().catch(()=>{});}}><DialogContent className="studio-dialog station-create-dialog" aria-describedby={undefined}><DialogHeader><DialogTitle>{assistantCreate?"Start with assistant":guidedCreate?"Your first station":"Create your station"}</DialogTitle></DialogHeader>{options ? assistantCreate ? <Suspense fallback={<p role="status">Loading station setup…</p>}><AssistantDraftStarter options={options} onBusyChange={setCreateBusy} onBack={()=>setAssistantCreate(false)} onCreated={(station,draft)=>void created(station,draft,true)}/></Suspense> : <><div className="station-create-assistant-choice"><Button variant="outline" disabled={createBusy} onClick={()=>setAssistantCreate(true)}>Start with assistant</Button></div><CreateStationForm key={guidedCreate?"guided":"ordinary"} options={options} invited={invited} onboarding={guidedCreate?onboarding:undefined} onDraftChange={draft=>{setupDraft.current=draft;}} onBusyChange={setCreateBusy} onClose={closeCreate} onCreated={(station,draft)=>void created(station,draft)}/></> : <div className="station-options-unavailable"><p>{loading ? "Loading your topics and sources…" : "Topics and sources could not be loaded."}</p>{!loading&&<Button variant="outline" onClick={()=>void refreshOptions().catch(error=>setError(message(error)))}>Try again</Button>}</div>}</DialogContent></Dialog>;

  if(!station) return <div className="station-directory page-width">
    <PageHeader title="Stations" className="station-directory-header" actions={<>{progress&&progress.status!=="not_started"&&<Button variant="outline" disabled={!canCreate||onboarding.saving.creation} onClick={()=>{if(progress.status==="completed"){const existing=channels.find(value=>value.id===progress.choices.station_id&&value.owned);if(existing)openStudio(existing,"details");}else void resumeSetup().catch(()=>{});}}>{progress.status==="completed"?"Edit first station":"Resume station setup"}</Button>}<Button disabled={!canCreate||onboarding.loading} onClick={openCreate}><Plus/>Create station</Button></>}/>
    {!canCreate&&<p className="plan-access-note">Creator or Studio access is required to create stations. Your saved work remains available.</p>}
    <div className="station-directory-tools">
      <div className="station-directory-search"><MagnifyingGlass/><Input aria-label="Search stations" placeholder="Search stations, topics or hosts" value={query} onChange={event=>setQuery(event.target.value)}/>{query && <button aria-label="Clear station search" onClick={()=>setQuery("")}><X/></button>}</div>
      <Select value={topicID||"all"} onValueChange={value=>setTopicID(value==="all"?"":value)}><SelectTrigger aria-label="Filter stations by topic"><SelectValue/></SelectTrigger><SelectContent><SelectItem value="all">All topics</SelectItem>{topics.filter(topic=>topic.enabled).map(topic=><SelectItem key={topic.id} value={topic.id}>{topic.name}</SelectItem>)}</SelectContent></Select>
    </div>
    <div className="station-directory-filters" role="group" aria-label="Station collections">{[["all","All stations"],["public","Public"],["my","My stations"],["community","Community"]].map(([id,label])=><button aria-pressed={category===id} key={id} onClick={()=>setCategory(id)}>{label}<span>{channels.filter(station=>id==="all"||stationCategory(station)===id).length}</span></button>)}</div>
    <div className="station-grid">{filtered.map(station=><StationCard key={station.id} station={station} topics={topics} currentId={currentId} favorite={favorites.includes(station.id)} onFavorite={()=>void favorite(station.id)} directoryTransition={directoryTransition} still={still}/>)}</div>
    {!filtered.length && <div className="station-directory-empty"><Broadcast size={36}/><h2>{query||topicID ? "No stations found" : category==="my" ? "You haven't made a station yet." : category==="community" ? "No community stations yet." : "No stations yet"}</h2><p>{query||topicID ? "Try a different search or topic." : category==="community" ? "Stations other listeners share will appear here." : "Start with a name and a private draft. You can add news sources and tune your hosts later."}</p><Button variant="outline" disabled={(!canCreate||onboarding.loading)&&!query&&!topicID} onClick={()=>query||topicID ? (setQuery(""),setTopicID("")) : openCreate()}>{query||topicID ? "Clear filters" : "Create station"}</Button></div>}
    {notes}
    {createDialog}
  </div>;

  const setupInProgress=progress?.status==="in_progress"&&(progress.choices.station_id===station.id||createdFirst.current?.id===station.id);
  const studioContent=(id:StudioSection["id"])=>{
    switch(id){
      case "drafts": return <>{setupInProgress&&<div className="creator-onboarding-banner" aria-label="First station setup"><div><h2>{progress!.choices.draft_id?"Save your first draft.":"Start with a private draft."}</h2></div><Button variant="ghost" disabled={onboarding.saving.creation} onClick={()=>void onboarding.change("creation",{action:"dismiss"}).catch(()=>{})}>Skip setup</Button></div>}<Suspense fallback={<p role="status" className="loading-state"><Loader placement="panel" />Opening drafts…</p>}><CreatorWorkspace key={station.id} station={station} onSaved={onSaved} onPlay={segment=>onPlayPublication(segment,station.id)} initialDraftId={progress?.status==="in_progress"&&progress.choices.station_id===station.id?progress.choices.draft_id:undefined} onDraftOpened={draft=>void firstDraft(draft.id).catch(()=>{})} onDraftSaved={draft=>void firstDraft(draft.id,true).catch(()=>{})}/></Suspense></>;
      case "assistant": return options ? <Suspense fallback={<p role="status">Loading assistant…</p>}><StationAssistant key={station.id} station={station} options={options} onSaved={onSaved} onClose={()=>openStudio(station,"drafts")}/></Suspense> : <p role="status">Loading permitted sources…</p>;
      case "details": return <StationDetailsForm key={`${station.id}-${station.settings_version}`} station={station} onSaved={onSaved}/>;
      case "brief": return <StationBriefSettings key={`${station.id}-${station.settings_version}`} station={station} onSaved={onSaved}/>;
      case "style": return <PlayerStyleSettings key={`${station.id}-${station.settings_version}`} station={station} onSaved={onSaved}/>;
      case "sound": return <TransitionSoundSettings key={`${station.id}-${station.settings_version}`} station={station} onSaved={onSaved} volume={volume}/>;
      case "hosts": return canHosts ? <VoiceSettings key={station.id} channel={station} onSaved={onSaved} isPlaying={isPlaying} onPreviewStart={onPreviewStart}/> : <p className="plan-access-note">Creator or Studio access is required to change hosts and voices.</p>;
      case "sources": return options ? <StationScope key={`${station.id}-${station.settings_version}`} station={station} options={options} onSaved={onSaved} onCatalogSaved={refreshOptions} canCatalogEdit={canCatalogEdit}/> : <p role="status">{loading?"Loading topics and sources…":"Topics and sources are unavailable."}</p>;
      case "rules": return <SelectionRules key={station.id} station={station} topics={topics} onSaved={onSaved}/>;
      case "budget": return <Suspense fallback={<p role="status" className="loading-state"><Loader placement="panel" />Loading usage limit…</p>}><ProductionBudgetControl key={station.id} stationId={station.id}/></Suspense>;
      case "audience": return <OwnerInsights key={station.id} stationId={station.id} refresh={station.settings_version}/>;
    }
  };
  return <div className="station-detail page-width" key={station.id} ref={page}>
    <Link className="station-back" to="/stations" viewTransition={!still}><ArrowLeft/>All stations</Link>
    <div className="station-detail-art station-card-art" data-tone={toneFor(station.id)} style={{viewTransitionName:moving?"station-art":undefined}}><StationArtwork id={station.id}/></div>
    <PageHeader className="station-detail-heading" title={station.name} titleStyle={{viewTransitionName:moving?"station-title":undefined}} status={<>{categoryName[stationCategory(station)]}{station.visibility==="private"&&" · Private"}</>} actions={<><FavoriteToggle name={station.name} favorite={favorites.includes(station.id)} onToggle={()=>void favorite(station.id)}/><ShareLink station={station.id} privateTo={station.visibility==="private"?"Only you":undefined}/><ListenButton air={currentId===station.id?air:undefined} starting={starting} onListen={()=>void listen()} onToggle={onToggle}/></>}/>
    <div className="station-detail-about">{station.description&&<p>{station.description}</p>}<div className="station-topic-tags">{stationTopics(station,topics).map(name=><Badge key={name} variant="secondary">{name}</Badge>)}</div></div>
    {tabs.length>1 && <nav className="station-tabs" aria-label="Station sections" ref={tabBar}>{tabs.map(tab=><NavLink key={tab.id} to={tab.to} end={tab.end} data-tab={tab.id}>{tab.label}</NavLink>)}</nav>}
    <div className="station-tab-panel" ref={tabPanel}>{studio ? <div className="station-studio">
      <nav className="studio-sections" aria-label="Studio sections" ref={sectionBar}>{sections.map(value=><Link key={value.id} to={studioPath(station.id,value.id)} aria-current={value.id===active.id?"page":undefined} data-tab={value.id}>{value.label}</Link>)}</nav>
      <div className="studio-panel station-editor" ref={sectionPanel}>{studioContent(active.id)}</div>
    </div> : shown==="stories" ? <Suspense fallback={<p role="status" className="loading-state"><Loader placement="panel" />Loading publications…</p>}><StationPublications key={station.id} station={station} onPlay={segment=>onPlayPublication(segment,station.id)} initialPublication={initialPublication}/></Suspense> : <div className="station-detail-grid">
      <section className="page-section station-detail-panel"><SectionHeading title="Hosts" actions={station.can_edit&&sections.some(value=>value.id==="hosts")&&<Link className="station-panel-edit" to={studioPath(station.id,"hosts")} aria-label="Edit hosts"><PencilSimple/></Link>}/>{station.hosts.map((host,index)=><article className="station-host-profile" data-host={index} key={host.id}><span>{host.name[0]}</span><div><h3>{host.name}<small>{host.role}</small></h3><p>{host.personality}</p><span className="host-voice-name">{host.voice}</span></div></article>)}</section>
      <section className="page-section station-detail-panel"><SectionHeading title={station.source_mode==="agent_session" ? "Private agent reports" : station.source_mode==="original_only" ? "Original stories" : "Reporting from"} actions={station.can_edit&&sections.some(value=>value.id==="sources")&&station.source_mode==="catalog"&&<Link className="station-panel-edit" to={studioPath(station.id,"sources")} aria-label="Edit sources"><PencilSimple/></Link>}/>{station.source_mode==="agent_session" || station.source_mode==="original_only" ? null : loading ? <p role="status">Loading sources…</p> : !station.can_edit ? null : options ? <div className="station-source-list">{options.sources.filter(source=>source.enabled&&(station.source_ids==null||station.source_ids.includes(source.id))).map(source=>source.url ? <a href={source.url} key={source.id} target="_blank" rel="noreferrer"><span>{source.name}</span><small>{source.categories.join(" · ") || sourceKindLabel(source.kind, "noun")}</small><ArrowRight/></a> : <div className="station-source-template" key={source.id}><span>{source.name}</span><small>{source.categories.join(" · ") || sourceKindLabel(source.kind, "noun")}</small></div>)}</div> : <p>Source details are temporarily unavailable.</p>}<div className="station-format"><Broadcast/><div><strong>{manual ? "Manual publication" : "Continuous conversation"}</strong></div></div></section>
    </div>}</div>
    {notes}
    {createDialog}
  </div>;
}

/** Starts this station, or controls it in place once it is the one on air. */
function ListenButton({air,starting,onListen,onToggle}:{air?:StationAir;starting:boolean;onListen:()=>void;onToggle:()=>void}){
  if(starting||air==="preparing")return <Button disabled aria-busy="true" data-preparing="true"><PlayPauseIcon playing/>Preparing…</Button>;
  if(air==="playing")return <Button onClick={onToggle}><PlayPauseIcon playing/>Pause</Button>;
  if(air==="paused")return <Button onClick={onToggle}><PlayPauseIcon playing={false}/>Resume</Button>;
  if(air==="waiting")return <Button disabled><Broadcast/>Listening</Button>;
  return <Button onClick={onListen}><PlayPauseIcon playing={false}/>Listen now</Button>;
}

function SelectionRules({station,topics,onSaved}:{station:Channel;topics:Topic[];onSaved:(station:Channel)=>void}){
  const publishers=useStationPublishers(station);
  return <Suspense fallback={<p role="status" className="loading-state"><Loader placement="panel" />Loading selection rules…</p>}><CurationSettingsForm channel={station} topics={topics.map(topic=>topic.name)} publishers={publishers} onSaved={onSaved}/><ProducerPreview channel={station}/></Suspense>;
}

function CreateStationForm({options,invited,onboarding,onCreated,onDraftChange,onClose,onBusyChange}:{options:StationOptions;invited:boolean;onboarding?:OnboardingController;onCreated:(station:Channel,draft:CreateStation)=>void;onDraftChange:(draft:CreateStation)=>void;onClose:(afterSave?:()=>Promise<boolean>)=>Promise<void>;onBusyChange:(busy:boolean)=>void}) {
  const { success, showSuccess } = useSaveFeedback();
  const catalogTopics=options.topics.filter(topic=>topic.enabled).map(topic=>topic.id),catalogSources=options.sources.filter(source=>source.enabled).map(source=>source.id);
  const defaults=(choices?:CreationChoices):CreateStation=>choices?{name:choices.name,description:choices.purpose,visibility:choices.visibility,topic_ids:[...choices.topic_ids],source_ids:[...choices.source_ids],source_mode:choices.source_mode,publication_mode:"manual"}:{name:"",description:"",visibility:"private",topic_ids:invited?[]:catalogTopics,source_ids:invited?[]:catalogSources,...(invited?{source_mode:"original_only" as const,publication_mode:"manual" as const}:{})};
  const [draft,setDraft]=useState<CreateStation>(()=>defaults(onboarding?.data?.creation.choices));
  const [step,setStep]=useState(Math.min(onboarding?.data?.creation.step||0,2));
  const [closing,setClosing]=useState(false);
  const [busy,setBusy]=useState(false),[error,setError]=useState("");
  const controller=useRef<AbortController|null>(null);useEffect(()=>()=>controller.current?.abort(),[]);
  useEffect(()=>{onDraftChange(draft);},[draft]);
  useEffect(()=>{onBusyChange(busy||closing);return()=>onBusyChange(false);},[busy,closing]);
  const original=draft.source_mode==="original_only";
  const canCreate=hasCapability(accountAuthority().session,"create_stations");
  const blocked=busy||closing||onboarding?.saving.creation;
  const choices=():CreationChoices=>({...onboarding!.data!.creation.choices,name:draft.name,purpose:draft.description,visibility:draft.visibility,source_mode:original?"original_only":"catalog",source_ids:original?[]:draft.source_ids,topic_ids:original?[]:draft.topic_ids});
  const advance=async(next:number)=>{setError("");try{const value=await onboarding!.change("creation",{action:"save",step:next,creation:choices()});if(value)setStep(next);}catch(error){setError(message(error));}};
  const save=async()=>{
    if(!canCreate)return;
    setBusy(true);setError("");const pending=new AbortController();controller.current=pending;
    try{
      if(onboarding){const saved=await onboarding.change("creation",{action:"save",step:3,creation:choices()});if(!saved||pending.signal.aborted)return;}
      const station=await api.createStation({...draft,name:draft.name.trim(),description:draft.description.trim(),...(original?{topic_ids:[],source_ids:[]}:{}),...(onboarding?{publication_mode:"manual" as const}:{})},pending.signal);
      if(!pending.signal.aborted)onCreated(station,draft);
    }catch(error){if(!pending.signal.aborted)setError(message(error));}
    finally{if(!pending.signal.aborted)setBusy(false);}
  };
  const close=async()=>{const pending=new AbortController();controller.current=pending;setClosing(true);setError("");try{await onClose(onboarding?()=>showSuccess(pending.signal):undefined);}catch(error){if(!pending.signal.aborted)setError(message(error));}finally{if(!pending.signal.aborted)setClosing(false);}};
  const reload=async()=>{const value=await onboarding!.refresh();if(value){setDraft(defaults(value.creation.choices));setStep(Math.min(value.creation.step,2));setError("");}};
  const details=<div className="station-editor-grid"><label className="form-field">Station name<Input required autoFocus maxLength={80} aria-label="Station name" placeholder="e.g. My science corner" value={draft.name} disabled={blocked} onChange={event=>setDraft(value=>({...value,name:event.target.value}))}/></label><label className="form-field">{onboarding?"Station purpose":"Description"}<Textarea aria-label={onboarding?"Station purpose":"Description"} rows={2} maxLength={500} placeholder="What will listeners hear?" value={draft.description} disabled={blocked} onChange={event=>setDraft(value=>({...value,description:event.target.value}))}/></label></div>;
  const sharing=<label className="form-choice station-share-check"><input type="checkbox" checked={draft.visibility==="community"} disabled={blocked} onChange={event=>setDraft(value=>({...value,visibility:event.target.checked?"community":"private"}))}/><span><strong>Share with the community</strong><small>{draft.visibility==="community"?"Anyone using Rill can discover this station. Drafts stay private until you publish.":"Only you can discover this station."}</small></span></label>;
  const sources=<><fieldset className="form-section station-source-mode" aria-labelledby="station-source-heading"><h3 id="station-source-heading">Where do your stories start?</h3><label className="form-choice"><input type="radio" name="source-mode" checked={original} disabled={blocked} onChange={()=>setDraft(value=>({...value,source_mode:"original_only",publication_mode:"manual",topic_ids:[],source_ids:[]}))}/><span><strong>Write my own stories</strong></span></label><label className="form-choice"><input type="radio" name="source-mode" checked={!original} disabled={blocked} onChange={()=>setDraft(value=>({...value,source_mode:invited||onboarding?"catalog":undefined,publication_mode:invited||onboarding?"manual":undefined,topic_ids:catalogTopics,source_ids:catalogSources}))}/><span><strong>Use news sources</strong></span></label>{(invited||onboarding||original) && <p className="creator-note">Drafts stay private until you publish.</p>}</fieldset>{!original&&<ScopePicker options={options} topics={draft.topic_ids} sources={draft.source_ids} disabled={blocked} onTopics={topic_ids=>setDraft(value=>({...value,topic_ids}))} onSources={source_ids=>setDraft(value=>({...value,source_ids}))}/>}</>;
  const sourceHelp=!original&&(!draft.topic_ids.length||!draft.source_ids.length)?`Choose ${!draft.topic_ids.length&&!draft.source_ids.length?"at least one topic and one news source":!draft.topic_ids.length?"at least one topic":"at least one news source"} to continue, or choose Write my own stories.`:"";
  const ready=!!draft.name.trim()&&(original||!!draft.topic_ids.length&&!!draft.source_ids.length);
  const canSubmit=canCreate&&!blocked&&(onboarding&&step===0?!!draft.name.trim():ready);
  return <form className="station-form station-create-form" onSubmit={event=>{event.preventDefault();if(!canSubmit)return;if(onboarding&&step<2)void advance(step+1);else void save();}}>
    {onboarding&&<div className="onboarding-step-label" aria-label="Station setup progress">{["Purpose","Sources","Hosts"].map((label,index)=><span key={label} className={index===step?"active":""}>{String(index+1).padStart(2,"0")} · {label}</span>)}</div>}
    {(!onboarding||step===0)&&details}
    {onboarding&&step===0&&sharing}
    {(!onboarding||step===1)&&sources}
    {(!onboarding||step===1)&&sourceHelp&&<p className="station-create-help" role="status">{sourceHelp}</p>}
    {!onboarding&&sharing}
    {onboarding&&step===2&&<section className="creator-onboarding-hosts" aria-label="Default station hosts"><h3>Meet your hosts.</h3><div>{onboarding.data!.creation.choices.hosts.map(host=><article key={host.id}><strong>{host.name}</strong><span>{host.voice}</span><span>{host.role}</span></article>)}</div></section>}
    {onboarding&&!canCreate&&<p className="plan-access-note">Creator or Studio access is required to continue. Your saved setup stays on this account.</p>}
    <StationFormActions error={error || onboarding?.error.creation} status={busy?"Creating station…":onboarding?.saving.creation?"Saving setup…":undefined}>{onboarding?.error.creation&&<Button type="button" variant="outline" disabled={blocked} onClick={()=>void reload()}>Reload saved choices</Button>}{onboarding&&step>0&&<Button type="button" variant="outline" disabled={blocked} onClick={()=>void advance(step-1)}><ArrowLeft/>Back</Button>}<Button type="button" variant="ghost" disabled={blocked} onClick={()=>void close()}>{onboarding&&<SuccessIcon success={success}/>} {onboarding?"Save & close":"Cancel"}</Button><Button disabled={!canSubmit}>{blocked?<Loader />:onboarding&&step<2?<ArrowRight/>:<Plus/>}{onboarding&&step<2?"Continue":onboarding?"Create station & open Studio":"Create station"}</Button></StationFormActions>
  </form>;
}

function StationDetailsForm({station,onSaved}:{station:Channel;onSaved:(station:Channel)=>void}){
  const { success, showSuccess } = useSaveFeedback();
  const [draft,setDraft]=useState({name:station.name,description:station.description,visibility:(station.visibility==="community"?"community":"private") as CreateStation["visibility"]});
  const [busy,setBusy]=useState(false),[error,setError]=useState(""),[conflict,setConflict]=useState(false);
  const controller=useRef<AbortController|null>(null);useEffect(()=>()=>controller.current?.abort(),[]);
  const dirty=draft.name!==station.name||draft.description!==station.description||draft.visibility!==station.visibility;
  const save=async()=>{const pending=new AbortController();controller.current=pending;setBusy(true);setError("");try{const updated=await api.saveStation(station.id,station.settings_version||1,draft,pending.signal);if(!pending.signal.aborted){if (!await showSuccess(pending.signal)) return;if(!pending.signal.aborted)onSaved(updated);}}catch(error){if(!pending.signal.aborted){setError(message(error));setConflict(error instanceof ApiError&&error.status===409);}}finally{if(!pending.signal.aborted)setBusy(false);}};
  return <><SectionHeading title="Details"/><form className="station-form station-overview-form" onSubmit={event=>{event.preventDefault();void save();}}><div className="station-editor-grid"><label className="form-field">Station name<Input required maxLength={80} value={draft.name} disabled={busy} onChange={event=>setDraft(value=>({...value,name:event.target.value}))}/></label><label className="form-field">Description<Textarea rows={3} maxLength={500} value={draft.description} disabled={busy} onChange={event=>setDraft(value=>({...value,description:event.target.value}))}/></label></div><label className="form-choice station-share-check"><input type="checkbox" checked={draft.visibility==="community"} disabled={busy||station.source_mode==="agent_session"} onChange={event=>setDraft(value=>({...value,visibility:event.target.checked?"community":"private"}))}/><span><strong>Share with the community</strong><small>{station.source_mode==="agent_session"?"This station and its project updates stay private.":draft.visibility==="community"?"Anyone using Rill can discover this station.":"Only you can discover this station."}</small></span></label><StationFormActions success={success} error={error} status={busy?"Saving station…":dirty?"Unsaved changes":"All changes saved."}>{conflict&&<Button type="button" variant="outline" disabled={busy} onClick={()=>void api.channel(station.id).then(onSaved).catch(error=>setError(message(error)))}>Reload station</Button>}<Button type="button" variant="ghost" disabled={busy||!dirty} onClick={()=>{setDraft({name:station.name,description:station.description,visibility:station.visibility==="community"?"community":"private"});setError("");}}>Cancel</Button><Button disabled={!dirty||busy||conflict||!draft.name.trim()}>{busy&&<Loader />}Save station</Button></StationFormActions></form></>;
}

function ScopePicker({options,topics,sources,onTopics,onSources,disabled=false}:{options:StationOptions;topics:string[];sources:string[];onTopics:(ids:string[])=>void;onSources:(ids:string[])=>void;disabled?:boolean}){
  const id=useId();
  const toggle=(ids:string[],id:string)=>ids.includes(id)?ids.filter(value=>value!==id):[...ids,id];
  const available=options.sources.filter(source=>source.enabled||sources.includes(source.id));
  return <div className="station-scope-grid"><fieldset className="form-section" aria-labelledby={`${id}-topics`}><h3 id={`${id}-topics`}>Topics <small>{topics.length} selected</small></h3><div className="station-choice-list">{options.topics.filter(topic=>topic.enabled||topics.includes(topic.id)).map(topic=><label className="form-choice" key={topic.id}><input type="checkbox" disabled={disabled||(!topic.enabled&&!topics.includes(topic.id))} checked={topics.includes(topic.id)} onChange={()=>onTopics(toggle(topics,topic.id))}/><span><strong>{topic.name}{!topic.enabled&&" (disabled)"}</strong>{topic.description&&<small>{topic.description}</small>}</span></label>)}</div></fieldset><fieldset className="form-section" aria-labelledby={`${id}-sources`}><h3 id={`${id}-sources`}>Sources <small>{sources.length} selected</small></h3><div className="station-choice-list">{(["catalog","owned"] as const).map(scope=>{const values=available.filter(source=>(source.scope==="owned"||source.owned?"owned":"catalog")===scope);return !!values.length&&<div className="station-source-group" key={scope}><h4>{scope==="catalog"?"Shared sources":"Your sources"}</h4>{values.map(source=><label className="form-choice" key={source.id}><input type="checkbox" disabled={disabled||(!source.enabled&&!sources.includes(source.id))} checked={sources.includes(source.id)} onChange={()=>onSources(toggle(sources,source.id))}/><span><strong>{source.name}{!source.enabled&&" (disabled)"}</strong><small>{source.categories.join(" · ") || sourceKindLabel(source.kind, "noun")}</small></span></label>)}</div>;})}</div></fieldset></div>;
}

function StationScope({station,options,onSaved,onCatalogSaved,canCatalogEdit}:{station:Channel;options:StationOptions;onSaved:(station:Channel)=>void;onCatalogSaved:()=>Promise<void>;canCatalogEdit:boolean}) {
  const { success, showSuccess } = useSaveFeedback();
  const savedTopics=station.topic_ids || options.topics.filter(topic=>station.labels.includes(topic.name)).map(topic=>topic.id);
  const savedSources=station.source_ids || options.sources.filter(source=>source.enabled).map(source=>source.id);
  const [topics,setTopics]=useState(savedTopics);
  const [sources,setSources]=useState(savedSources);
  const dirty=topics.length!==savedTopics.length||topics.some(id=>!savedTopics.includes(id))||sources.length!==savedSources.length||sources.some(id=>!savedSources.includes(id));
  const [busy,setBusy]=useState(false),[error,setError]=useState(""),[conflict,setConflict]=useState(false);
  const [topic,setTopic]=useState<Topic|null>(null),[source,setSource]=useState<SourceConfig|null>(null);
  const controller=useRef<AbortController|null>(null);useEffect(()=>()=>controller.current?.abort(),[]);
  const save=async()=>{const pending=new AbortController();controller.current=pending;setBusy(true);setError("");try{const curation=station.curation || {stories_per_show:5,max_age_hours:168,max_segment_seconds:180,diversity:"balanced"};const updated=await api.saveCuration(station.id,station.settings_version||1,options.topics.filter(topic=>topics.includes(topic.id)).map(topic=>topic.name),curation,pending.signal,{topic_ids:topics,source_ids:sources});if(!pending.signal.aborted){if (!await showSuccess(pending.signal)) return;if(!pending.signal.aborted)onSaved(updated);}}catch(error){if(!pending.signal.aborted){setError(message(error));setConflict(error instanceof ApiError&&error.status===409);}}finally{if(!pending.signal.aborted)setBusy(false);}};
  const showOwned = !!(station.owned && options.can_create_sources && hasCapability(accountAuthority().session, "create_sources") && station.publication_mode === "manual" && station.source_mode !== "agent_session" && station.source_mode !== "original_only");
  const activity = useSourceActivity(showOwned);
  if(station.source_mode==="agent_session")return <SectionHeading title="Sources" description="This station follows reviewed updates from your agent sessions."/>;
  if(station.source_mode==="original_only")return <SectionHeading title="Sources" description="Original-only stations use your own stories; connect feeds in a station with news sources."/>;
  return <><SectionHeading title="Sources" description="Your collected news stays private; published stories share saved source text with their audience."/><form className="station-form station-scope-form" onSubmit={event=>{event.preventDefault();void save();}}><ScopePicker options={options} topics={topics} sources={sources} onTopics={setTopics} onSources={setSources} disabled={busy}/><StationFormActions success={success} error={error} status={busy?"Saving sources…":dirty?"Unsaved changes":"All changes saved."}>{conflict&&<Button type="button" variant="outline" disabled={busy} onClick={()=>void api.channel(station.id).then(onSaved).catch(error=>setError(message(error)))}>Reload station</Button>}<Button type="button" variant="ghost" disabled={busy||!dirty} onClick={()=>{setTopics(savedTopics);setSources(savedSources);setError("");}}>Cancel</Button><Button disabled={busy||conflict||!topics.length||!sources.length}>{busy&&<Loader />}Save topics & sources</Button></StationFormActions></form>
    <fieldset className="form-section" disabled={busy}>
    {showOwned && <OwnedSources options={options} activity={activity} onChanged={onCatalogSaved} onCreated={id=>setSources(values=>values.includes(id)?values:[...values,id])}/>}
    {canCatalogEdit && <section className="station-catalog"><SectionHeading title="Topic & source catalog" description="Catalog changes apply to every station that uses these topics and sources."/><div className="station-catalog-grid"><div><div className="station-catalog-heading"><h3>Topics</h3><Button size="sm" variant="outline" onClick={()=>setTopic({...emptyTopic})}><Plus/>Add topic</Button></div>{options.topics.map(topic=><button className="station-catalog-row" key={topic.id} onClick={()=>setTopic(topic)} aria-label={`Edit ${topic.name} topic`}><span>{topic.name}<small>{options.connections.filter(connection=>connection.topic_id===topic.id&&connection.enabled).length} source connections{!topic.enabled&&" · Disabled"}</small></span><PencilSimple/></button>)}</div><div><div className="station-catalog-heading"><h3>Sources</h3><Button size="sm" variant="outline" onClick={()=>setSource({...emptySource})}><Plus/>Add source</Button></div>{options.sources.filter(source=>source.scope!=="owned"&&!source.owned).map(source=><button className="station-catalog-row" key={source.id} onClick={()=>setSource(source)} aria-label={`Edit ${source.name} source`}><span>{source.name}<small>{source.categories.join(" · ") || sourceKindLabel(source.kind)}{!source.enabled&&" · Disabled"}</small></span><PencilSimple/></button>)}</div></div></section>}
    </fieldset>
    <Dialog open={!!topic} onOpenChange={open=>{if(!open)setTopic(null);}}><DialogContent className="studio-dialog pipeline-dialog" aria-describedby={undefined}><DialogHeader><DialogTitle>{topic?.id ? `Edit ${topic.name}` : "Add topic"}</DialogTitle></DialogHeader>{topic&&<div className="admin-dialog-body"><Suspense fallback={<p className="loading-state"><Loader placement="panel" />Loading topic editor…</p>}><TopicEditor key={topic.id} topic={topic} current={options.topics.find(value=>value.id===topic.id)} sources={options.sources} connections={options.connections} onSaved={async value=>{setTopic(value);await onCatalogSaved();if(!topics.includes(value.id))setTopics(old=>[...old,value.id]);}} onConnectionsSaved={onCatalogSaved} onCancel={()=>setTopic(null)}/></Suspense></div>}</DialogContent></Dialog>
    <Dialog open={!!source} onOpenChange={open=>{if(!open)setSource(null);}}><DialogContent className="studio-dialog pipeline-dialog" aria-describedby={undefined}><DialogHeader><DialogTitle>{source?.id ? <>Edit {source.kind==="bluesky"?<bdi>{source.name}</bdi>:source.name}</> : "Add source"}</DialogTitle></DialogHeader>{source&&<div className="admin-dialog-body"><Suspense fallback={<p className="loading-state"><Loader placement="panel" />Loading source editor…</p>}><SourceEditor key={source.id} source={source} current={options.sources.find(value=>value.id===source.id)} onSaved={async()=>{await onCatalogSaved();setSource(null);}} onCancel={()=>setSource(null)}/></Suspense></div>}</DialogContent></Dialog>
  </>;
}
