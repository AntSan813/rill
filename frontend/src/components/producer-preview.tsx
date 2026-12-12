import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useRef, useState } from "react";
import { ListNumbers } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { SectionHeading } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { SelectionDetails } from "@/components/selection-details";
import { api, type Channel, type CurationPreview } from "@/lib/api";

export function ProducerPreview({channel}:{channel:Channel}) {
  const [open,setOpen]=useState(false);
  const [preview,setPreview]=useState<CurationPreview|null>(null);
  const [error,setError]=useState("");
  const [loading,setLoading]=useState(false);
  const [retry,setRetry]=useState(0);
  const request=useRef(0);
  useEffect(()=>{
    if (!open) return;
    const controller=new AbortController();const run=++request.current;
    setLoading(true);setError("");setPreview(null);
    void api.curationPreview(channel.id,controller.signal).then(value=>{if (!controller.signal.aborted && run===request.current)setPreview(value);}).catch(error=>{if (!controller.signal.aborted && run===request.current)setError(error instanceof Error ? error.message : "The lineup could not be inspected.");}).finally(()=>{if (!controller.signal.aborted && run===request.current)setLoading(false);});
    return()=>controller.abort();
  },[open,channel.id,channel.settings_version,retry]);
  return <section className="producer-preview" aria-label="Producer preview"><SectionHeading title="Lineup preview" actions={<Button variant="outline" aria-expanded={open} onClick={()=>setOpen(value=>!value)}><ListNumbers/>{open ? "Close preview" : "Preview next lineup"}</Button>} />
    {open && <div className="preview-content">

      {loading && <p role="status" className="settings-help"><Loader />Inspecting the next lineup</p>}
      {error && <p role="alert" className="voice-form-error">{error}<Button variant="ghost" onClick={()=>setRetry(value=>value+1)}>Retry preview</Button><ReportProblemButton fromError /></p>}
      {preview && <><p className="preview-counts"><strong>{preview.eligible_stories}</strong> eligible of {preview.total_stories} stories <span>{preview.excluded.too_old} outside the age window · {preview.excluded.outside_topics} outside your topics{preview.excluded.future_dated ? ` · ${preview.excluded.future_dated} future-dated` : ""}{preview.excluded.judged ? ` · ${preview.excluded.judged} excluded by story judge` : ""}</span></p>
      {!preview.items.length ? <div className="usage-empty"><h3>No stories match these preferences yet.</h3><p>{channel.publication_mode==="manual" ? "Publish a segment in Studio, or review the saved story age window. An old reported transcript keeps its original age." : "Widen the age window or choose more topics to give the producer more reporting to work with."}</p></div> : <ol className="preview-lineup">{preview.items.map((item,index)=><li key={item.story_id}><span className="preview-position">{String(index+1).padStart(2,"0")}</span><div><div className="preview-story-heading"><h3>{item.title}</h3><Badge variant="outline">{item.breaking ? "Breaking" : item.mode==="new" ? "First coverage" : item.mode==="update" ? "Update" : item.mode==="authored" ? "Authored" : "Recap"}</Badge></div><SelectionDetails selection={item.selection}/></div></li>)}</ol>}
      {!!preview.judgments?.length && <details className="preview-judgments"><summary>Story judgments ({preview.judgments.length})</summary><ul>{preview.judgments.map(item => <li key={item.story_id}><strong>{item.title}</strong><p>{item.excluded ? "Not aired" : item.judgment.weight === "deep" ? "Deep dive" : item.judgment.weight} · {item.judgment.kind.replaceAll("_", " ")} — {item.judgment.reason}</p><small>{item.judgment.provider} / {item.judgment.model}</small></li>)}</ul></details>}
      <p className="settings-help"><Button variant="ghost" onClick={()=>setRetry(value=>value+1)}>Check lineup again</Button></p></>}
    </div>}
  </section>;
}
