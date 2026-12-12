import { ReportProblemButton } from "@/components/listener-reporter";
import { sourceAddressLabel, sourceHost, sourceInitials, sourceKindLabel } from "@/lib/sources";
import { useEffect, useId, useRef, useState } from "react";
import { CheckCircle } from "@phosphor-icons/react";
import { PageSection } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group";
import { Loader } from "@/components/loader";
import { api, ApiError, BLUESKY_QUERY_RUNES, BLUESKY_SEARCH_LIMIT, WEBSITE_LINK_PATTERN_MAX_LENGTH, type SourceConfig, type SourceDiscovery, type SourceAlternative, type SourceCandidate } from "@/lib/api";
import { articleHostAllowed } from "@/lib/fuller-evidence-api";
import { sourceFailure } from "@/lib/pipeline-copy";
import { toneFor } from "@/lib/tone";
import "@/components/fuller-evidence.css";

function previewError(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.code === "no_feed_found") return "No RSS or Atom feed was found at this address.";
    if (error.code === "preview_limit") return "Too many previews; try again in a few minutes.";
    if (error.code === "not_public_address") return "Use a public website or feed address that works without sign-in.";
    if (error.code === "invalid_feed_url") return "Enter a valid website or feed address.";
    if (error.code === "invalid_query") return `Enter a Bluesky name, handle or profile link. Keep name searches to ${BLUESKY_QUERY_RUNES} characters.`;
    if (/^(account_not_found|account_unavailable|rate_limited|invalid_response)$/.test(error.code)) {
      const description = sourceFailure(error.code);
      return `${description[0].toUpperCase()}${description.slice(1)}.${error.code === "account_unavailable" ? " Rill can't follow it." : ""}`;
    }
    if (/^(http_\d+|timeout|unreachable|too_large|robots_disallowed|robots_unavailable|no_items_found|not_html)$/.test(error.code)) {
      const description = sourceFailure(error.code);
      return `${description[0].toUpperCase()}${description.slice(1)}. Try again or use another address.`;
    }
  }
  return error instanceof Error ? error.message : "The source could not be previewed. Check its address and try again.";
}

const identity = (url: string, kind: SourceConfig["kind"] | "", pattern = "") => JSON.stringify([url, kind, kind === "website" ? pattern : ""]);

function alternativeChoices(previous: SourceDiscovery | null, next: SourceDiscovery): SourceAlternative[] {
  if (next.kind !== "rss" && next.kind !== "website") return [];
  const previousChoices = previous && (previous.kind === "rss" || previous.kind === "website")
    ? [{ kind: previous.kind, url: previous.url, title: previous.name }, ...previous.alternatives] : [];
  const seen = new Set([identity(next.url, next.kind)]);
  return [...previousChoices, ...next.alternatives].filter(value => {
    if (value.kind !== "rss" && value.kind !== "website") return false;
    const key = identity(value.url, value.kind);
    if (seen.has(key)) return false;
    seen.add(key); return true;
  });
}

export function SourcePreview({ url, kind, website, bluesky, creating, admin, allowedHosts, customHosts, disabled, onAddressChange, onPatternChange, onFound, onPending }: {
  url: string; kind: SourceConfig["kind"]; website?: SourceConfig["website"]; bluesky?: SourceConfig["bluesky"]; creating: boolean; admin: boolean; allowedHosts: string[]; customHosts: boolean; disabled: boolean;
  onAddressChange: (url: string) => void; onPatternChange: (pattern: string) => void; onFound: (value: SourceDiscovery) => void; onPending: () => void;
}) {
  const [preview, setPreview] = useState<SourceDiscovery | null>(null), [busy, setBusy] = useState(false), [error, setError] = useState("");
  const [tab, setTab] = useState(kind === "bluesky" ? "bluesky" : "website");
  const [query, setQuery] = useState(""), [candidates, setCandidates] = useState<SourceCandidate[] | null>(null), [selected, setSelected] = useState("");
  const candidateID = useId();
  const [editingPattern, setEditingPattern] = useState(!creating);
  const finding = creating && !(kind === "website" && editingPattern);
  const pattern = website?.link_pattern || "";
  const request = useRef<AbortController | null>(null), requestIdentity = useRef("");
  useEffect(() => {
    // Discovery replaces address, kind and options together. Preserve that
    // result; external edits invalidate every outstanding lookup instead.
    if (identity(url, kind, pattern) !== requestIdentity.current) {
      request.current?.abort(); setPreview(null); setCandidates(null); setError(""); setBusy(false);
    }
  }, [url, kind, pattern]);
  useEffect(() => () => request.current?.abort(), []);
  const invalidate = () => {
    request.current?.abort(); requestIdentity.current = "";
    setPreview(null); setCandidates(null); setSelected(""); setError(""); setBusy(false); onPending();
  };
  const start = () => {
    request.current?.abort(); const controller = new AbortController(); request.current = controller;
    requestIdentity.current = identity(url, kind, pattern);
    setBusy(true); setPreview(null); setError(""); onPending();
    return controller;
  };
  const inspect = async (address: string, selectedKind: SourceConfig["kind"] | "", controller: AbortController) => {
    const next = await api.sourcePreview({ url: address, kind: selectedKind, ...(selectedKind === "website" && kind === "website" && address === url ? { website: { link_pattern: pattern } } : {}), ...(admin ? { allowed_hosts: customHosts ? allowedHosts : [] } : {}) }, { admin, signal: controller.signal });
    if (controller.signal.aborted) return;
    const alternatives = alternativeChoices(selectedKind ? preview : null, next);
    requestIdentity.current = identity(next.url, next.kind, next.website?.link_pattern);
    if (next.kind === "bluesky") {
      if (tab !== "bluesky") setQuery(sourceAddressLabel(next));
      setTab("bluesky");
    }
    setPreview({ ...next, alternatives }); onFound(next);
  };
  const load = async (address = url, selectedKind: SourceConfig["kind"] | "" = finding ? "" : kind) => {
    const controller = start();
    try { await inspect(address, selectedKind, controller); }
    catch (error) { if (!controller.signal.aborted) setError(previewError(error)); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const findAccount = async () => {
    const controller = start(); setCandidates(null); setSelected("");
    try {
      const result = await api.sourceSearch({ kind: "bluesky", query: query.trim() }, { admin, signal: controller.signal });
      if (controller.signal.aborted) return;
      const choices = result.candidates.slice(0, BLUESKY_SEARCH_LIMIT);
      if (choices.length === 1) {
        setSelected(choices[0].url);
        await inspect(choices[0].url, "bluesky", controller);
      } else setCandidates(choices);
    } catch (error) { if (!controller.signal.aborted) setError(previewError(error)); }
    finally { if (!controller.signal.aborted) setBusy(false); }
  };
  const switchTab = (value: string) => {
    if (value === tab) return;
    invalidate(); setTab(value); setEditingPattern(false); onAddressChange("");
  };
  const accountSearch = creating && tab === "bluesky";
  const fixedAccount = !creating && kind === "bluesky";
  const alternatives = preview?.alternatives || [];
  return <Tabs value={tab} onValueChange={switchTab} className="source-lookup">
    {creating && <TabsList aria-label="Source kind"><TabsTrigger value="website" disabled={disabled}>Website or feed</TabsTrigger><TabsTrigger value="bluesky" disabled={disabled}>Bluesky</TabsTrigger></TabsList>}
    <TabsContent value={tab} className="source-lookup-content">
      {!creating && <div className="source-preview-kind"><span>Source kind</span><Badge variant="outline">{sourceKindLabel(kind, "noun")}</Badge></div>}
      <div className="form-field source-find-field"><label htmlFor="source-address">{accountSearch ? "Bluesky name or handle" : creating ? "Website or feed address" : "Source address"}</label><div className="source-find-row"><Input id="source-address" required={!accountSearch} type={accountSearch || fixedAccount ? "text" : "url"} readOnly={fixedAccount} dir={fixedAccount ? "ltr" : undefined} value={accountSearch ? query : fixedAccount ? sourceAddressLabel({ kind, url, bluesky }) : url} disabled={disabled} onChange={event => {
        invalidate();
        if (accountSearch) { setQuery(event.target.value); onAddressChange(""); }
        else { if (creating) setEditingPattern(false); onAddressChange(event.target.value); }
      }} onKeyDown={event => { if (event.key === "Enter") { event.preventDefault(); if (!disabled && !busy && (accountSearch ? query : url).trim()) void (accountSearch ? findAccount() : load()); } }} placeholder={accountSearch ? "Name, @handle or bsky.app link" : "https://example.com/news"}/><Button type="button" variant={creating ? "default" : "outline"} disabled={disabled || busy || !(accountSearch ? query : url).trim()} onClick={() => void (accountSearch ? findAccount() : load())}>{busy && <Loader />}{accountSearch || finding ? "Find" : "Preview"}</Button></div>
        {fixedAccount && <a className="source-profile-link" href={url} target="_blank" rel="noreferrer">Open on Bluesky</a>}
        {creating && tab === "website" && url.trim().startsWith("@") && <p className="settings-help">For a Bluesky account, use the Bluesky tab.</p>}
      </div>
      {tab === "website" && kind === "website" && <div className="source-website-settings">
        <p className="settings-help">Rill will check this page every hour for new posts.</p>
        {editingPattern ? <div className="form-field"><label htmlFor="source-link-pattern">Article link pattern</label><Input id="source-link-pattern" value={pattern} disabled={disabled} maxLength={WEBSITE_LINK_PATTERN_MAX_LENGTH} aria-describedby="source-link-pattern-help" placeholder="/news/*" onChange={event => { invalidate(); onPatternChange(event.target.value); }}/><p className="settings-help" id="source-link-pattern-help">Use * for one path segment. Leave blank to detect article links on each check.</p></div> : <p className="source-pattern-readback">Article links: <code>{pattern || "Detect automatically"}</code><Button type="button" variant="ghost" size="sm" disabled={disabled} onClick={() => setEditingPattern(true)}>Change</Button></p>}
      </div>}
      {busy && <p role="status" className="settings-help">{accountSearch ? "Finding Bluesky posts…" : finding ? "Finding a source…" : "Reading source…"}</p>}
      {error && <p role="alert" className="voice-form-error">{error}<ReportProblemButton fromError /></p>}
      {candidates && (candidates.length ? <RadioGroup aria-label="Bluesky accounts" value={selected} disabled={disabled} onValueChange={address => { setSelected(address); void load(address, "bluesky"); }} className="source-candidates">
        {candidates.map((candidate, index) => <label className="source-candidate" data-selected={selected === candidate.url} key={candidate.url} htmlFor={`${candidateID}-${index}`}>
          <RadioGroupItem id={`${candidateID}-${index}`} value={candidate.url} aria-label={`${candidate.name} @${candidate.handle}${candidate.verified ? " Verified" : ""}${candidate.bot ? " Bot" : ""}`}/>
          <span className="source-candidate-initials" data-tone={toneFor(candidate.url)} aria-hidden="true">{sourceInitials(candidate.name)}</span>
          <span className="source-candidate-identity"><span className="source-candidate-name"><bdi>{candidate.name}</bdi>{candidate.verified && <CheckCircle role="img" aria-label="Verified" weight="fill"/>}{candidate.bot && <Badge variant="secondary">Bot</Badge>}</span><span className="source-candidate-handle"><bdi dir="ltr">@{candidate.handle}</bdi></span>{candidate.description && <span className="source-candidate-description">{candidate.description}</span>}</span>
        </label>)}
      </RadioGroup> : <p role="status" className="settings-help">No Bluesky accounts match. Try their handle, like @name.bsky.social.</p>)}
      {preview && <PageSection title={preview.kind === "bluesky" ? "Latest posts" : "Latest items"} description={preview.kind === "bluesky" ? "Rill reads this account's own posts and quote posts. It skips reposts and replies." : admin ? "Inspect the source’s articles and capture permissions before saving." : "These are the articles Rill can read from this source."} className="source-preview">
        <div className="source-discovery-heading"><Badge variant="outline">{sourceKindLabel(preview.kind, preview.kind === "bluesky" ? "badge" : "noun")}</Badge><strong>{preview.kind === "bluesky" ? <><bdi>{preview.name}</bdi><span> · <bdi dir="ltr">{sourceAddressLabel(preview)}</bdi></span></> : preview.name}</strong></div>
        {preview.items.length ? <ol className="feed-preview-items">{preview.items.map((item, index) => {
          const captureURL = preview.kind === "bluesky" ? item.linked_url || "" : item.url;
          const allowed = articleHostAllowed(captureURL, allowedHosts);
          const date = item.published_at && !Number.isNaN(Date.parse(item.published_at)) ? new Date(item.published_at) : null;
          return <li key={`${item.url}-${index}`}><article>
            <h3><a href={item.url} target="_blank" rel="noreferrer">{item.title}</a></h3>
            {date ? <time className="feed-preview-count" dateTime={item.published_at}>{new Intl.DateTimeFormat("en", { month: "short", day: "numeric", year: "numeric", ...(preview.kind === "bluesky" ? { hour: "numeric", minute: "2-digit" } as const : {}) }).format(date)}</time> : preview.kind === "website" && <p className="feed-preview-count">Date when Rill first sees it</p>}
            <p className="feed-preview-summary">{item.summary || "No summary supplied."}</p>
            {item.linked_url && <a className="feed-preview-link" href={item.linked_url} target="_blank" rel="noreferrer">Links to {sourceHost(item.linked_url)}</a>}
            {admin && <><p className="feed-preview-count">Summary: {item.summary_words.toLocaleString()} words</p><a className="feed-preview-link" href={item.url} target="_blank" rel="noreferrer">{item.url}</a><p className="feed-preview-facts">{preview.kind === "rss" && <span>{item.full_article_in_feed ? `Full article in feed: ${item.full_article_words.toLocaleString()} words` : "Full article in feed: No"}</span>}<span>{allowed ? "Article host allowed" : "Article host not allowed"}</span></p></>}
          </article></li>;
        })}</ol> : <p className="settings-help">{preview.kind === "bluesky" ? "This account hasn't posted yet." : "No items found in this source."}</p>}
        {!!alternatives.length && <div className="source-preview-alternatives"><p>Also found</p>{alternatives.map(value => <Button key={`${value.kind}-${value.url}`} type="button" variant="outline" disabled={disabled || busy} onClick={() => void load(value.url, value.kind)}>{value.kind === "website" ? "Follow the page instead" : `Use RSS feed ${value.title || value.url}`}</Button>)}</div>}
      </PageSection>}
    </TabsContent>
  </Tabs>;
}
