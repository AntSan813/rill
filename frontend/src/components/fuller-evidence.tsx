import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Switch } from "@/components/ui/switch";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { SOURCE_ARTICLE_HOST_LIMIT, type FullerEvidence, type FullerEvidenceConfig } from "@/lib/models";
import "@/components/fuller-evidence.css";

export function FullerEvidenceFields({ value, disabled, website = false, bluesky = false, defaultHosts = [], defaultNote, onHostsEdited, onChange }: { value?: FullerEvidenceConfig; disabled: boolean; website?: boolean; bluesky?: boolean; defaultHosts?: string[]; defaultNote?: string; onHostsEdited?: () => void; onChange: (value: FullerEvidenceConfig) => void }) {
  const policy = value || { enabled: false, allowed_hosts: [], permission_note: "" };
  return <section className="fuller-evidence-fields" aria-label="Permitted article text">
    <label className="full-article-switch"><Switch checked={policy.enabled} disabled={disabled} onCheckedChange={enabled => onChange({ ...policy, enabled, allowed_hosts: policy.allowed_hosts.length ? policy.allowed_hosts : defaultHosts })} />Use full articles</label>
    <p className="settings-help">{bluesky ? "Fetch articles linked from posts, from permitted hosts." : website ? "Fetch article text from permitted hosts." : "Fetch linked article pages from permitted hosts. Full articles in the feed are used automatically."}</p>
    {policy.enabled && <div className="fuller-evidence-permission"><div className="form-field"><label htmlFor="permitted-article-hosts">Permitted article hosts</label><Input id="permitted-article-hosts" aria-describedby="permitted-article-help" value={policy.allowed_hosts.join(", ")} placeholder="news.example.com, research.example.com" disabled={disabled} onChange={event => { onHostsEdited?.(); onChange({ ...policy, allowed_hosts: event.target.value.split(",").map(value => value.trim()) }); }} /><p className="settings-help" id="permitted-article-help">{bluesky ? "Suggested from this account's linked articles." : website ? "Suggested from the listing page’s site." : "Suggested from this feed and its recent article links."} Edit up to {SOURCE_ARTICLE_HOST_LIMIT} sites, without paths or wildcards. Subdomains are included.</p></div>
      <div className="form-field"><label htmlFor="article-variant">Article variant</label>
        <Select value={policy.article_variant || "normal"} disabled={disabled} onValueChange={value => { const next = { ...policy }; delete next.article_variant; onChange(value === "amp" ? { ...next, article_variant: "amp" } : next); }}>
          <SelectTrigger id="article-variant" aria-describedby="article-variant-help"><SelectValue /></SelectTrigger>
          <SelectContent><SelectItem value="normal">Normal article</SelectItem><SelectItem value="amp">AMP</SelectItem></SelectContent>
        </Select>
        <p className="settings-help" id="article-variant-help">Use AMP only when this publisher supports it. Citations keep the normal article URL.</p>
      </div>
      <label className="form-field">Permission basis<Textarea aria-label="Permission basis" maxLength={500} rows={3} value={policy.permission_note} disabled={disabled} placeholder={defaultNote || "Uses the site-wide permission basis."} onChange={event => onChange({ ...policy, permission_note: event.target.value })} /></label><p className="settings-help">Leave blank to use the site-wide permission basis.</p></div>}
  </section>;
}

const fallback: Record<Exclude<FullerEvidence["status"], "acquired" | "in_feed">, string> = {
  not_permitted: "Article capture was not permitted.",
  fetch_failed: "The article page could not be fetched.",
  extraction_failed: "Readable article text could not be extracted.",
  limit_reached: "The article capture limit was reached.",
};
export function FullerEvidenceReadback({ value, plain = false }: { value?: FullerEvidence; plain?: boolean }) {
  if (!value) return null;
  if (value.status !== "acquired" && value.status !== "in_feed") return <p className="fuller-evidence-fallback">{plain ? "Feed excerpt used" : "RSS fallback"} · {fallback[value.status]}</p>;
  return <details className="fuller-evidence-readback"><summary>{value.status === "in_feed" ? "Full article from feed" : "Captured article text"}{value.truncated ? " · Bounded excerpt" : ""}</summary><p className="fuller-evidence-note">{value.acquired_at && <>Captured {new Date(value.acquired_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}. </>}Capture does not verify these claims.</p><p className="fuller-evidence-text">{value.text}</p></details>;
}
