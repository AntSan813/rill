"""Create an editable Obsidian Excalidraw diagram and matching portable SVG.

Run from any directory. Outputs stay in the repository until explicitly copied
to the vault. All text anchors have eight-character IDs and arrows bind to boxes.
"""
import html
import json
import argparse
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent / "docs" / "curation"
BG, INK, MUTED = "#faf7f0", "#292723", "#6c675d"
ACCENT, BORDER = "#a66a21", "#c7bdad"


class Diagram:
    def __init__(self, status="current"):
        self.elements, self.svg = [], []
        self.status = status

    def element(self, kind, x, y, w, h, color=INK, fill="transparent"):
        element = dict(id=f"f{len(self.elements):07d}", type=kind, x=x, y=y,
                       width=w, height=h, angle=0, strokeColor=color,
                       backgroundColor=fill, fillStyle="solid", strokeWidth=1.5,
                       strokeStyle="solid", roughness=0, opacity=100, groupIds=[],
                       frameId=None, roundness=None, seed=100+len(self.elements),
                       version=1, versionNonce=100+len(self.elements), isDeleted=False,
                       boundElements=None, updated=1790899200000, link=None, locked=False)
        self.elements.append(element)
        return element

    def text(self, x, y, value, size=18, color=INK):
        lines=value.splitlines()
        element=self.element("text",x,y,max(map(len,lines))*size*.62,len(lines)*size*1.3,color)
        element.update(text=value,originalText=value,fontSize=size,fontFamily=2,
                       textAlign="left",verticalAlign="top",containerId=None,
                       autoResize=True,lineHeight=1.3)
        for i,line in enumerate(lines):
            self.svg.append(f'<text x="{x}" y="{y+size+i*size*1.3}" font-size="{size}" fill="{color}">{html.escape(line)}</text>')
        return element

    def box(self,x,y,label,title,body,fill):
        start=len(self.elements)
        element=self.element("rectangle",x,y,432,176,BORDER,fill)
        element["roundness"]={"type":3}
        self.svg.append(f'<rect x="{x}" y="{y}" width="432" height="176" rx="10" fill="{fill}" stroke="{BORDER}" stroke-width="1.5"/>')
        self.text(x+24,y+17,label,12,MUTED)
        self.text(x+24,y+46,title,25)
        self.text(x+24,y+88,body,17,MUTED)
        for child in self.elements[start:]: child["groupIds"]=["group-"+element["id"]]
        return element

    def arrow(self,start,end,side):
        if side=="right":
            a=[start["x"]+432+8,start["y"]+88]; b=[end["x"]-8,end["y"]+88]
            first,last=[1,.5],[0,.5]
        elif side=="left":
            a=[start["x"]-8,start["y"]+88]; b=[end["x"]+432+8,end["y"]+88]
            first,last=[0,.5],[1,.5]
        elif side=="up":
            a=[start["x"]+216,start["y"]-8]; b=[end["x"]+216,end["y"]+176+8]
            first,last=[.5,0],[.5,1]
        else:
            a=[start["x"]+216,start["y"]+176+8]; b=[end["x"]+216,end["y"]-8]
            first,last=[.5,1],[.5,0]
        element=self.element("arrow",*a,abs(b[0]-a[0]),abs(b[1]-a[1]),ACCENT)
        element.update(points=[[0,0],[b[0]-a[0],b[1]-a[1]]],lastCommittedPoint=None,
                       startBinding={"elementId":start["id"],"focus":0,"gap":8,"fixedPoint":first},
                       endBinding={"elementId":end["id"],"focus":0,"gap":8,"fixedPoint":last},
                       startArrowhead=None,endArrowhead="arrow",elbowed=False)
        for target in [start,end]:
            target["boundElements"]=(target["boundElements"] or [])+[{"id":element["id"],"type":"arrow"}]
        self.svg.append(f'<path d="M{a[0]},{a[1]} L{b[0]},{b[1]}" fill="none" stroke="{ACCENT}" stroke-width="2" marker-end="url(#arrow)"/>')

    def save(self, name="News curation", title="FinalFM curation", description="Source-backed reporting and conversations"):

        output = ROOT / "planned" if self.status == "planned" else ROOT
        output.mkdir(parents=True,exist_ok=True)
        ids={element["id"] for element in self.elements}
        assert len(ids)==len(self.elements) and all(len(value)==8 for value in ids)
        texts=[element for element in self.elements if element["type"]=="text"]
        for element in self.elements:
            if element["type"]=="arrow":
                assert element["startBinding"]["elementId"] in ids and element["endBinding"]["elementId"] in ids
        scene={"type":"excalidraw","version":2,"source":"https://excalidraw.com","elements":self.elements,"appState":{"viewBackgroundColor":BG,"gridSize":None},"files":{}}
        index="\n\n".join(f'{element["text"]} ^{element["id"]}' for element in texts)
        markdown='---\nexcalidraw-plugin: parsed\ntags: [excalidraw, finalfm, architecture]\nexcalidraw-export-transparent: false\nexcalidraw-export-dark: false\nexcalidraw-export-padding: 24\n---\n\n# Excalidraw Data\n\n## Text Elements\n'+index+'\n\n%%\n## Drawing\n```json\n'+json.dumps(scene,ensure_ascii=False,indent=2)+'\n```\n%%\n'
        markdown = markdown.replace("tags: [excalidraw, finalfm, architecture]", f"tags: [excalidraw, finalfm, architecture, {self.status}]\ndiagram-status: {self.status}")
        (output/f"{name}.excalidraw.md").write_text(markdown)
        svg=f'<svg xmlns="http://www.w3.org/2000/svg" width="1560" height="1110" viewBox="0 0 1560 1110" role="img"><title>{html.escape(title)}</title><desc>{html.escape(description)}</desc><defs><marker id="arrow" markerWidth="9" markerHeight="8" refX="8" refY="4" orient="auto"><path d="M0,0 L8,4 L0,8" fill="none" stroke="{ACCENT}" stroke-width="1.5"/></marker></defs><rect width="1560" height="1110" fill="{BG}"/><g font-family="Arial,Helvetica,sans-serif">'+''.join(self.svg)+'</g></svg>\n'
        (output/f"{name}.svg").write_text(svg)
        print(f"Created {self.status} diagram: {name}; text anchors and arrow bindings valid.")


def heading(title, subtitle, status="current"):
    diagram=Diagram(status)
    label = "TARGET EXPERIENCE" if status == "planned" else "IMPLEMENTED SYSTEM"
    diagram.text(48,30,f"FINALFM  /  {label}",13,MUTED)
    diagram.text(48,70,title,42)
    diagram.text(48,130,subtitle,18,MUTED)
    return diagram


def pipeline():
    d=heading("From source reports to a continuous station","Catalog and creator-owned evidence stay isolated; stations choose eligible sources, topics, hosts and airtime preferences.")
    a=d.box(48,208,"1  /  ACQUISITION","Sources and connections","Catalog and owned RSS configurations\nBounded public-network requests\nOne fetch shared across due connections", "#edf2f7")
    b=d.box(560,208,"2  /  REPORTS","Keep the source evidence","Scope + URL identify a current report\nDated title, excerpt, publisher and link\nReport versions preserve corrections", "#edf2f7")
    c=d.box(1072,208,"3  /  STORIES","Build an evolving story","Match and develop within one scope\nEvidence revisions retain all sources\nDevelopments differ from corroboration", "#edf2f7")
    d4=d.box(1072,480,"4  /  CLASSIFICATION","Topics feed stations","Editable keyword rules classify reports\nA story can belong to several topics\nStations select from enabled topics", "#fcf2e2")
    e=d.box(560,480,"5  /  PRODUCER","Select and explain","Eligible sources before context ranking\nRelevance, age, importance and variety\nSaved lineup reasons; dated context", "#fcf2e2")
    f=d.box(48,480,"6  /  HOSTS","Mara and Jules converse","One writer; facts and useful follow-ups\nWord cap checked before grounding review\nSparse evidence stays concise", "#edf7f3")
    g=d.box(48,752,"7  /  SEGMENTS","Freeze each conversation","Transcript, evidence, revision and cast\nEach segment is independently playable\nOriginal recordings stay reusable", "#edf7f3")
    h=d.box(560,752,"8  /  QUEUE SNAPSHOTS","Keep the station moving","Exact publication, evidence and cast\nStation-scoped coverage identity\nShared snapshots remain immutable", "#fcf2e2")
    i=d.box(1072,752,"9  /  LISTENING","Share each recording","Active story + one next while playing\nOne saved recording serves every listener\nWait when eligible coverage is heard", "#edf7f3")
    for start,end,side in [(a,b,"right"),(b,c,"right"),(c,d4,"down"),(d4,e,"left"),(e,f,"left"),(f,g,"down"),(g,h,"right"),(h,i,"right")]:d.arrow(start,end,side)
    d.text(48,975,"INSPECTION & COST",12,ACCENT)
    d.text(48,1004,"Admin follows fetches → report versions → story revisions → host stages → saved queues. Reads never generate audio.",17,MUTED)
    d.text(48,1042,"Creator drafts add original stories and edited transcripts through the same immutable publication and access boundaries.",17,MUTED)
    d.save("News curation","FinalFM source-to-radio pipeline")


def schema():
    d=heading("Database relationships","Physical SQLite schema · Boxes group related tables · Many-to-many relationships use the named join tables.")
    sources=d.box(48,208,"CONFIGURATION","Sources","sources: catalog or private owner config\nsource_reports: sources ⇄ reports\nNames are unique within owner scope", "#edf2f7")
    topics=d.box(560,208,"CONFIGURATION","Topics and connections","topics: editable rules and enabled state\ntopic_sources: sources ⇄ topics\nEach connection owns its fetch schedule", "#fcf2e2")
    channels=d.box(1072,208,"CONFIGURATION","Stations","channels: ownership, sharing and cast\nchannel_topics: stations ⇄ topics\nSelected source IDs + settings in JSON", "#fcf2e2")
    reports=d.box(48,480,"EVIDENCE","Reports","articles: scope + canonical URL\nreport_versions: immutable snapshots\nreport_topics: source-backed classification", "#edf2f7")
    stories=d.box(560,480,"EVIDENCE","Stories","stories + story_versions: current / history\nstory_reports: many reports → one story\nMatching and development stay in scope", "#edf2f7")
    segments=d.box(1072,480,"PUBLICATION","Segments","creator_drafts + station_publications\nsegments: frozen script, evidence and cast\nstation_segment_coverage: heard identity", "#edf7f3")
    fetches=d.box(48,752,"OBSERVABILITY","Fetch attempts","fetch_runs: source configuration snapshot\nfetch_reports: exact report version seen\nEvery attempt has its own outcome", "#edf2f7")
    runtime=d.box(560,752,"OPERATIONS","History and checkpoints","pipeline_events + pipeline_checkpoints\nusage_events + usage_settings\nfeedback_reports: exact segment reports", "#fcf2e2")
    editions=d.box(1072,752,"PUBLICATION","Queues and playout","shows: immutable queue snapshots\nshow_segments: snapshots ⇄ segments\nchannel_playout: current production queue", "#edf7f3")
    for start,end,side in [(sources,topics,"right"),(topics,channels,"right"),(sources,reports,"down"),(topics,stories,"down"),(reports,stories,"right"),(stories,segments,"right"),(reports,fetches,"down"),(segments,editions,"down")]:d.arrow(start,end,side)
    d.text(48,975,"RELATIONAL EDGES + IMMUTABLE JSON",12,ACCENT)
    d.text(48,1004,"Join tables make routing and provenance inspectable. JSON snapshots preserve the exact evidence and cast used at publication.",17,MUTED)
    d.text(48,1042,"Article / Channel / Show are legacy names for Report / Station / Queue snapshot. Catalog edits do not rewrite history.",17,MUTED)
    d.save("Database schema","FinalFM SQLite database schema")


def schedules():
    d=heading("One source, independent topic schedules","Catalog example: Research checks every 2 minutes; Business every 10. Sharing stays inside one acquisition scope.")
    fast=d.box(48,208,"CONNECTION A","Research ← source","Enabled · interval: 2 minutes\nOwn last attempt / last success / next due\nOnly its own attempts advance its clock", "#edf2f7")
    planner=d.box(560,208,"SERVER WORKER","Find due connections","Enabled source + enabled topic + due time\nGroup due connections by source ID\nConfiguration edits wake the worker", "#fcf2e2")
    slow=d.box(1072,208,"CONNECTION B","Business ← same source","Enabled · interval: 10 minutes\nDoes not consume Research's checks\nStale edits cannot overwrite its schedule", "#edf2f7")
    fetch=d.box(560,480,"SHARED ACQUISITION","Fetch the source once","RSS connector behind a registry\nAt most four sources fetch in parallel\nStore attempt and exact report versions", "#edf7f3")
    deliverfast=d.box(48,752,"DELIVERY A","Classify for Research","Process when Research is due\nMatch its editable keyword rules\nRecord matched reports and story effects", "#edf2f7")
    deliverslow=d.box(1072,752,"DELIVERY B","Classify for Business","Process when Business is due\nUse the same fetch when both are due\nIts own rules can match different reports", "#edf2f7")
    for start,end,side in [(fast,planner,"right"),(slow,planner,"left"),(planner,fetch,"down"),(fetch,deliverfast,"down"),(fetch,deliverslow,"down")]:d.arrow(start,end,side)
    d.text(48,975,"EXAMPLE TIMELINE",12,ACCENT)
    d.text(48,1004,"Minute 0: both connections, one fetch. Minutes 2 / 4 / 6 / 8: Research only. Minute 10: both connections, one fetch.",17,MUTED)
    d.text(48,1042,"Cadence is a minimum interval, not an exact delivery guarantee. Long fetch / producer cycles can delay the next scheduled attempt.",17,MUTED)
    d.save("Source schedules","FinalFM source-topic fetch scheduling")


def updates():
    d=heading("Added evidence or a story development?","Two counters preserve provenance while avoiding another breaking-news announcement for identical corroboration.")
    fetch=d.box(48,208,"1  /  OBSERVATION","Read a report","Preserve publisher, time and source URL\nIgnore retrieval-time-only changes\nCorrected reports keep prior versions", "#edf2f7")
    match=d.box(560,208,"2  /  GROUPING","Find the event","Same scoped URL keeps its story\nExact headlines or confident AI\nSame event + scope; receipt saved", "#edf2f7")
    compare=d.box(1072,208,"3  /  COMPARISON","Compare the reported text","Existing report: title / excerpt changed?\nNew report: does it add enough novel text?\nNo model call for this first-pass decision", "#fcf2e2")
    decision=d.box(560,480,"4  /  INSPECTABLE HEURISTIC","Qualifying development?","Corrections qualify conservatively\nNew report: ≥3 novel tokens and ≥20%\nDecision and reason saved with revision", "#fcf2e2")
    evidence=d.box(48,752,"NO  /  CORROBORATION","Evidence grows","Evidence revision advances\nDevelopment and freshness stay unchanged\nReuse the complete saved conversation", "#edf2f7")
    development=d.box(1072,752,"YES  /  NEW OR CHANGED REPORTING","Update coverage is eligible","Evidence + development versions advance\nProducer can select a new / update segment\nPast conversations remain immutable", "#edf7f3")
    for start,end,side in [(fetch,match,"right"),(match,compare,"right"),(compare,decision,"down"),(decision,evidence,"down"),(decision,development,"down")]:d.arrow(start,end,side)
    d.text(48,975,"REFINEMENT TARGET",12,ACCENT)
    d.text(48,1004,"This is text novelty, not semantic fact checking. Paraphrases can over-trigger; subtle but important changes can be missed.",17,MUTED)
    d.text(48,1042,"Use Admin story revisions and the actual conversations to propose better thresholds, merge rules, summaries and ranking decisions.",17,MUTED)
    d.save("Story updates","FinalFM evidence and development versions")


def station_queue():
    d=heading("Finite listening, one story at a time","Each listener has a finite selection. Reporting, immutable publications and recordings remain shared.")
    pool=d.box(48,208,"EDITORIAL SCOPE","Eligible story pool","Selected sources, topics and age window\nAutomatic and creator publications\nCurrent access and withdrawal rules", "#edf2f7")
    eligible=d.box(560,208,"LISTENER COVERAGE","Find what remains unheard","Exclude exact completed / active coverage\nStyle edits retain coverage and news age\nSkips remain unheard; run-only deferral", "#edf2f7")
    order=d.box(1072,208,"READ-ONLY SELECTION","Choose the next story","Arrivals → fresh → older unheard coverage\nConfigured batch; full-pool incoming count\nReady audio cannot bypass fresh coverage", "#fcf2e2")
    prepare=d.box(1072,480,"EXPLICIT / ACTIVE LISTENING","Prepare and play","Pin the exact selected publication\nShare authorized cached recordings\nOne speculative successor per occurrence", "#edf7f3")
    complete=d.box(560,480,"STORY BOUNDARY","Record completion","Only completed story playback counts\nPersist exact occurrence; retry idempotently\nKeep account and station attribution", "#edf7f3")
    recheck=d.box(48,480,"NEXT BOUNDARY","Recheck the next choice","New reporting never interrupts speech\nNew arrivals take the next boundary\nCue or buffered exact-pair host segue", "#fcf2e2")
    wait=d.box(48,752,"NO UNHEARD COVERAGE","We'll be back","Active session waits for new ready stories\nNo filler or automatic exhaustion replay\nOutages and blocked work stay distinct", "#edf2f7")
    resume=d.box(560,752,"NEW SEGMENT READY","Continue the active session","Recheck access and current session\nReturn to exact preparation and playback\nBrowser blocks audio? Show Resume", "#edf7f3")
    stop=d.box(1072,752,"PAUSE / STOP / REPLACE","Prevent automatic restart","Cancel browser preparation and waiting\nLate results cannot restart playback\nOnly explicit Resume starts again", "#fcf2e2")
    for a,b,side in [(pool,eligible,"right"),(eligible,order,"right"),(order,prepare,"down"),(prepare,complete,"left"),(complete,recheck,"left"),(recheck,eligible,"up"),(recheck,wait,"down"),(wait,resume,"right"),(resume,prepare,"up"),(prepare,stop,"down")]:d.arrow(a,b,side)
    d.text(48,975,"BOUNDED PREPARATION",12,ACCENT)
    d.text(48,1004,"One next recording may remain unheard. Arrival churn cannot expand that allowance; accepted server jobs finish into shared cache.",17,MUTED)
    d.text(48,1042,"Standalone playback stops after its selected story. Waiting, preparation and transitions add no audible listening time.",17,MUTED)
    d.save("Station queue","FinalFM finite station listening")


def stations_and_listeners():
    d=heading("Stations and listener records","Authenticated accounts scope ownership and listening. Trusted local mode remains available for development.")
    profile=d.box(48,208,"ACCOUNT ACCESS","Listener identity","accounts + account_sessions\naccount_login_codes: one-use sign-in\nLive owner / listener / admin authorization", "#edf2f7")
    preferences=d.box(560,208,"PREFERENCES","Personal choices","listener_preferences: favorites + speed\nVolume + transition style; partial saves\nOpening settings does not count listening", "#edf2f7")
    stations=d.box(1072,208,"STATIONS","Independent configuration","channels + channel_topics\nCast, source IDs and curation in JSON\nOne current queue pointer per station", "#fcf2e2")
    sessions=d.box(48,480,"MEASURED LISTENING","Sessions","listener_sessions: listener + session key\nPinned account / test flag; optional station\nCumulative milliseconds; ended flag", "#edf7f3")
    segment_time=d.box(560,480,"MEASURED LISTENING","Time by recording","listener_segment_time: session ⇄ segment\nMonotonic complete snapshots\nRetries and duplicate snapshots add no time", "#edf7f3")
    segments=d.box(1072,480,"PUBLICATION","Story conversations","segments + shows + show_segments\nImmutable cast and source snapshots\nShared recordings; one successor buffer", "#fcf2e2")
    daily=d.box(48,752,"INSIGHTS","Daily activity","listener_activity: UTC day + segment\nOnly accepted positive listening deltas\nPauses, seeking and transitions excluded", "#edf7f3")
    history=d.box(560,752,"COMPLETIONS","Heard to the end","listener_completion_facts: exact occurrences\nStation coverage suppresses heard stories\nLegacy history keeps unknown scope", "#edf2f7")
    costs=d.box(1072,752,"ADMINISTRATION","Model accounting","usage_events + usage_settings\nPre-dispatch allowances; persistent Stop\nUnknown prices remain unknown", "#fcf2e2")
    for start,end,side in [(profile,preferences,"right"),(preferences,stations,"right"),(profile,sessions,"down"),(sessions,segment_time,"right"),(segment_time,segments,"right"),(stations,segments,"down"),(sessions,daily,"down"),(segment_time,history,"down"),(segments,costs,"down")]:d.arrow(start,end,side)
    d.text(48,975,"SETTINGS HAVE TWO AUDIENCES",12,ACCENT)
    d.text(48,1004,"Listeners see time, daily activity, stations, favorites and history. Admin sees source pipelines, producer records and costs.",17,MUTED)
    d.text(48,1042,"Owner totals exclude self-listening, test traffic and unassigned history. Waiting and transitions add no audible time.",17,MUTED)
    d.save("Stations and listeners","FinalFM station ownership and listener database model")


def planned_station():
    d=heading("A station waits when you are caught up","Target listener flow · Owners curate the pool; listener coverage determines what remains to hear.", "planned")
    pool=d.box(48,208,"1  /  EDITORIAL SCOPE","Owner-approved pool","Selected sources, topics and publications\nOriginal and generated material\nAccess and withdrawal rules apply", "#edf2f7")
    eligible=d.box(560,208,"2  /  LISTENER STATE","Eligible and unheard","Exact covered developments, across sessions\nStyle edits do not manufacture freshness\nReading and skips do not count as heard", "#edf2f7")
    order=d.box(1072,208,"3  /  HARD PRIORITIES","Choose the next segment","Ready private guest → fresh developments\nThen older unheard eligible stories\nNo eligible unheard content → waiting (7)", "#fcf2e2")
    prepare=d.box(1072,480,"4  /  EXPLICIT PLAYBACK","Prepare and play","Share eligible cached audio; bound new jobs\nFreeze the active conversation\nPrepare at most one successor", "#edf7f3")
    complete=d.box(560,480,"5  /  STORY BOUNDARY","Record completion","Only a completed story marks coverage heard\nSkips and partial plays remain unheard\nNew arrivals never interrupt active speech", "#edf7f3")
    recheck=d.box(48,480,"6  /  NEXT BOUNDARY","Recheck the next choice","Revalidate content, access and session\nNew stories replace old backlog next\nReturn to (2), or wait when exhausted", "#fcf2e2")
    wait=d.box(48,752,"7  /  NO UNHEARD CONTENT","We'll be back","An active session can stay waiting\nNo filler, automatic replay or speech job\nPreparing / outage have different states", "#edf2f7")
    resume=d.box(560,752,"8  /  NEW SEGMENT READY","Continue the active session","New eligible media resumes at (4)\nRecheck session and permissions first\nBrowser blocks audio? Show Resume", "#edf7f3")
    stop=d.box(1072,752,"ANY TIME  /  PAUSE OR STOP","Stay stopped","Cancel the browser wait and preparation\nLate results cannot restart playback\nOnly explicit Resume starts listening again", "#fcf2e2")
    for a,b,side in [(pool,eligible,"right"),(eligible,order,"right"),(order,prepare,"down"),(prepare,complete,"left"),(complete,recheck,"left"),(recheck,eligible,"up"),(recheck,wait,"down"),(wait,resume,"right"),(resume,prepare,"up"),(prepare,stop,"down")]:d.arrow(a,b,side)
    d.text(48,975,"BOUNDARIES ARE THE CONTRACT",12,ACCENT)
    d.text(48,1004,"New arrivals change the next choice, never the active conversation. A ready guest belongs only to its authorized requester.",17,MUTED)
    d.text(48,1042,"Private guest conversations are a later capability. WP02 evaluates ordering quality within the station listening contract.",17,MUTED)
    d.save("Planned station experience","Planned station listening and caught-up waiting","Target station experience with finite listening foundations and future private guest conversations.")


def creator_publishing():
    d=heading("One creator workflow, a story worth exploring","Target design · A story holds context and evidence; a segment is one immutable spoken treatment.", "planned")
    setup=d.box(48,208,"1  /  STATION","Set the editorial identity","Public handle, subjects and supported hosts\nScoped sources for generated coverage\nOriginal-only stations can start without RSS", "#edf2f7")
    draft=d.box(560,208,"2  /  ONE PRIVATE WORKSPACE","Story and script draft","Write or edit speaker turns\nAdd story context and optional references\nSave recoverably; no generation on save", "#edf2f7")
    review=d.box(1072,208,"3  /  OWNER REVIEW","Check before publication","Inspect evidence, authorship and changes\nOptional explicit, budgeted audio preview\nEdited claims invalidate stale approval", "#fcf2e2")
    publish=d.box(1072,480,"4  /  EXPLICIT PUBLISH","Freeze reviewed revisions","Pin story + script + cast + access scope\nAudio must match the published transcript\nLater edits preserve earlier recordings", "#edf7f3")
    story=d.box(560,480,"5  /  READABLE STORY","Let listeners explore","Context, references and matching transcript\nDeliberate Play; reading uses no provider\nBeta links respect invitation access", "#edf7f3")
    listen=d.box(48,480,"6  /  LISTENING","Join the station experience","Published content becomes eligible\nFresh / unheard selection; no fake breaking\nListener decides when to start or stop", "#edf7f3")
    insight=d.box(48,752,"7  /  OWNER OVERVIEW","Understand the audience","Listeners, audible minutes, publications\nDefined period and known data coverage\nExclude self-listening and private identities", "#edf2f7")
    share=d.box(560,752,"8  /  LATER COHORT TRIAL","Share selected statistics","Preview a simple aggregate card\nOwner explicitly exports or shares it\nAudience counts are not cash entitlements", "#fcf2e2")
    guest=d.box(1072,752,"OPTIONAL LATER  /  EXPLICIT REQUEST","Ask for a deeper segment","Private, bounded research and AI guest\nReady result queues next for its requester\nWider publication needs a reviewed version", "#fcf2e2")
    for a,b,side in [(setup,draft,"right"),(draft,review,"right"),(review,publish,"down"),(publish,story,"left"),(story,listen,"left"),(listen,insight,"down"),(insight,share,"right"),(story,guest,"down")]:d.arrow(a,b,side)
    d.text(48,975,"SMALL FIRST RELEASE",12,ACCENT)
    d.text(48,1004,"One editor, simple story context and verified owner totals. Rich layouts, public analytics and guests do not gate the first cohort.",17,MUTED)
    d.text(48,1042,"Private guests, shareable audience cards and assisted drafting extend the initial manual publishing workflow.",17,MUTED)
    d.save("Creator publishing","Planned creator stories, publication and owner insight","Creator workflow with publication foundations and future controlled statistics sharing and guest conversations.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, default=ROOT)
    ROOT = parser.parse_args().output
    pipeline()
    schema()
    schedules()
    updates()
    station_queue()
    stations_and_listeners()
    planned_station()
    creator_publishing()
