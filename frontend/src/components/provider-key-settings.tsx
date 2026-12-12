import { ReportProblemButton } from "@/components/listener-reporter";
import { useState, type FormEvent } from "react";
import { Check, Plus } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Loader } from "@/components/loader";
import { PageSection } from "@/components/page-header";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { AISelectContent } from "@/components/ai-picker";
import { Select, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { ModelSettings, ProviderAPIType, ProviderDefinition, ProviderPreset, ProviderUpdate } from "@/lib/model-settings-api";

const operationNames = { writer: "Writer", reviewer: "Checker", grouping: "Story grouping", segue: "Segues", assistant: "Station assistant", matcher: "Story matching", judge: "Story judge" } as const;
const usedBy = (provider: string, selections: Pick<ModelSettings["settings"], "text" | "speech" | "roles">) => {
  const operations = Object.entries(operationNames).filter(([role]) => (selections.roles?.[role as keyof typeof operationNames]?.model || selections.text).provider === provider).map(([, label]) => label as string);
  if (selections.speech.provider === provider) operations.push("Host voices");
  if (!operations.length && selections.text.provider === provider) operations.push("Default text");
  return operations;
};
const providerStatus = (provider: ProviderDefinition) => provider.key_source === "deployment" ? `Set by deployment · ${provider.key_env}` : `Missing — add ${provider.key_env} to secrets`;
const formats: { id: ProviderAPIType; label: string }[] = [
  { id: "anthropic", label: "Anthropic" }, { id: "openai", label: "OpenAI" },
  { id: "gemini", label: "Gemini" }, { id: "openai-compatible", label: "OpenAI compatible" },
];
type ProviderDraft = { id: string; preset: string; revision: number; name: string; apiType: ProviderAPIType; address: string; rpm: string; attempts: string; wait: string; existing: boolean; dataCollection: "deny" | "allow"; zeroDataRetention: boolean };
const draftFrom = (value: ProviderPreset, existing?: ProviderDefinition): ProviderDraft => ({
  id: existing?.id || "", preset: value.id, revision: existing?.revision || 0, name: value.id === "custom" ? "" : value.name, apiType: value.api_type,
  address: value.base_url, rpm: value.limits.requests_per_minute == null ? "" : String(value.limits.requests_per_minute),
  attempts: String(value.limits.max_attempts), wait: String(value.limits.max_retry_wait_seconds), existing: !!existing,
  dataCollection: existing?.request_options?.data_collection || "deny", zeroDataRetention: existing?.request_options?.zero_data_retention || false,
});
const whole = (value: string, min: number, max: number) => value.trim() !== "" && Number.isInteger(Number(value)) && Number(value) >= min && Number(value) <= max;
const slug = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60).replace(/-+$/g, "");
const entryID = (name: string, providers: ProviderDefinition[], reservedIDs: string[]) => {
  const base = slug(name); let id = base, suffix = 2;
  while (["preview", "none", "auto", ...reservedIDs].includes(id) || providers.some(provider => provider.id === id)) id = `${base}-${suffix++}`;
  return id;
};
const publicAddress = (address: string) => { try { const url = new URL(address); return url.protocol === "https:" && !url.username && !url.password && !url.search && !url.hash; } catch { return false; } };

export function ProviderKeySettings({ providers, presets, reservedIDs, disabled, selections, onSave, onRemove }: {
  providers: ProviderDefinition[]; presets: ProviderPreset[]; reservedIDs: string[]; disabled: boolean; selections: Pick<ModelSettings["settings"], "text" | "speech" | "roles">;
  onSave: (id: string, value: ProviderUpdate) => Promise<void>;
  onRemove: (provider: ProviderDefinition) => Promise<void>;
}) {
  const [draft, setDraft] = useState<ProviderDraft | null>(null), [busy, setBusy] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [removing, setRemoving] = useState(""), [confirmRemove, setConfirmRemove] = useState(false);
  const editing = !!draft?.existing;
  const open = (value: ProviderDraft) => { setDraft(value); setError(""); setNotice(""); setConfirmRemove(false); };
  const update = (field: keyof ProviderDraft, value: string) => { setDraft(previous => previous ? { ...previous, [field]: value } : previous); setError(""); };
  const valid = draft && !!draft.name.trim() && !!(draft.existing ? draft.id : slug(draft.name)) && publicAddress(draft.address.trim())
    && (!draft.rpm.trim() || Number.isFinite(Number(draft.rpm)) && Number(draft.rpm) >= .01 && Number(draft.rpm) <= 60000) && whole(draft.attempts, 1, 10) && whole(draft.wait, 1, 600);
  const save = async (event: FormEvent) => {
    event.preventDefault(); if (!draft || !valid || busy || disabled) return;
    setBusy(true); setError(""); setNotice("");
    try {
      await onSave(draft.existing ? draft.id : entryID(draft.name, providers, reservedIDs), {
        revision: draft.revision, name: draft.name.trim(), api_type: draft.apiType, base_url: draft.address.trim(),
        limits: { ...(draft.rpm.trim() ? { requests_per_minute: Number(draft.rpm) } : {}), max_attempts: Number(draft.attempts), max_retry_wait_seconds: Number(draft.wait) },
        request_options: draft.apiType === "openai-compatible" ? { data_collection: draft.dataCollection, zero_data_retention: draft.zeroDataRetention } : {},
      });
      setDraft(null); setNotice(`${draft.name.trim()} saved. Changes apply to new requests.`);
    } catch (error) {
      setError(error instanceof Error ? error.message : "The provider could not be saved.");
    } finally { setBusy(false); }
  };
  const remove = async (provider: ProviderDefinition) => {
    const uses = usedBy(provider.id, selections);
    if (uses.length) { setError(`This provider is used by ${uses.join(", ")}. Choose another provider for those operations and save AI settings before removing it.`); setConfirmRemove(false); return; }
    setRemoving(provider.id); setError(""); setNotice("");
    try { await onRemove(provider); setDraft(null); setNotice(`${provider.name} removed.`); }
    catch (error) { setError(error instanceof Error ? error.message : "The provider could not be removed."); }
    finally { setRemoving(""); }
  };
  return <PageSection className="system-provider-settings" title="Providers" description="Choose connections and limits here. Configure provider API keys in your .env file or server environment variables." actions={<Button type="button" variant="outline" size="sm" disabled={disabled || busy || !!removing || !presets.length} onClick={() => open(draftFrom(presets[0]))}><Plus />Add provider</Button>}>
    <div className="system-provider-list">
      {providers.map(provider => {
        const uses = usedBy(provider.id, selections);
        return <article className="system-provider-card" data-provider={provider.id} key={provider.id}>
          <div className="system-provider-heading"><div><h3>{provider.name}</h3><span className="system-provider-status" data-ready={provider.ready}>{providerStatus(provider)}</span></div><p title={provider.base_url}>{provider.base_url}</p></div>
          <p className="system-provider-policy">{provider.limits.requests_per_minute ? `${provider.limits.requests_per_minute} requests/min` : "No limit"} · up to {provider.limits.max_attempts} {provider.limits.max_attempts === 1 ? "try" : "tries"} · waits up to {provider.limits.max_retry_wait_seconds} s</p>
          {provider.api_type === "openai-compatible" && <p className="system-provider-policy">Data collection {(provider.request_options?.data_collection || "deny") === "deny" ? "denied" : "allowed"}{provider.request_options?.zero_data_retention && " · Zero data retention required"}</p>}
          <p className="system-provider-usage">{uses.length ? `Used by: ${uses.join(", ")}` : "Not used"}</p>
          <Button type="button" variant="outline" size="sm" aria-label={`Edit ${provider.name} provider`} disabled={disabled || busy || !!removing} onClick={() => open(draftFrom(provider, provider))}>Edit</Button>
        </article>;
      })}
      {!providers.length && <p className="page-empty">Add a provider to choose models for your operations.</p>}
    </div>
    {error && !draft && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}
    {notice && <p className="voice-saved" role="status"><Check />{notice}</p>}
    <Dialog open={!!draft} onOpenChange={open => { if (!open && !busy && !removing) { setDraft(null); setError(""); } }}>
      <DialogContent className="system-provider-dialog">
        <DialogHeader><DialogTitle>{editing ? "Edit provider" : "Add provider"}</DialogTitle><DialogDescription>Connection and limits apply to new requests.</DialogDescription></DialogHeader>
        {draft && <form onSubmit={event => void save(event)} className="system-provider-form">
          <div className="system-provider-form-scroll"><fieldset disabled={disabled || busy || !!removing} className="system-provider-fields">
            {!editing && <section className="system-provider-form-group" aria-label="Service"><h3>Service</h3><label className="sr-only" htmlFor="provider-service">Service</label><Select value={draft.preset} onValueChange={id => { const preset = presets.find(preset => preset.id === id); if (preset) { setDraft(draftFrom(preset)); setError(""); } }}><SelectTrigger id="provider-service" aria-label="Provider preset"><SelectValue /></SelectTrigger><AISelectContent>{presets.map(preset => <SelectItem key={preset.id} value={preset.id}>{preset.id === "custom" ? "Custom" : preset.name}</SelectItem>)}</AISelectContent></Select></section>}
            <section className="system-provider-form-group" aria-label="Connection"><h3>Connection</h3><div className="system-provider-form-grid"><label>Name<Input aria-label="Provider name" value={draft.name} maxLength={100} onChange={event => update("name", event.target.value)} placeholder="My provider" /></label>
              <label>API format<Select value={draft.apiType} onValueChange={value => update("apiType", value)}><SelectTrigger aria-label="Provider API format"><SelectValue /></SelectTrigger><AISelectContent>{formats.map(format => <SelectItem key={format.id} value={format.id}>{format.label}</SelectItem>)}</AISelectContent></Select></label></div>
            <label>Address<Input aria-label="Provider address" type="url" value={draft.address} onChange={event => update("address", event.target.value)} placeholder="https://api.example.com/v1" autoComplete="off" /></label></section>
            <section className="system-provider-form-group" aria-label="Key"><h3>Key</h3><p className="settings-help">{editing ? providerStatus(providers.find(provider => provider.id === draft.id)!) : "Save the provider to see its deployment variable name."}</p></section>
            {draft.apiType === "openai-compatible" && <section className="system-provider-form-group" aria-label="Data policy"><h3>Data policy</h3><label>Provider data collection<Select value={draft.dataCollection} onValueChange={value => update("dataCollection", value)}><SelectTrigger aria-label="Provider data collection"><SelectValue /></SelectTrigger><AISelectContent><SelectItem value="deny">Deny</SelectItem><SelectItem value="allow">Allow</SelectItem></AISelectContent></Select></label><label className="system-checkbox"><input type="checkbox" aria-label="Require zero data retention" checked={draft.zeroDataRetention} onChange={event => { setDraft(previous => previous && ({ ...previous, zeroDataRetention: event.target.checked })); setError(""); }} /><span>Require zero data retention</span></label><p className="settings-help">OpenRouter routes only to endpoints meeting this policy. Structured requests always require parameter support. Other compatible services must support these gateway options.</p></section>}
            <section className="system-provider-form-group" aria-label="Limits"><h3>Limits</h3><div className="system-provider-limits"><label>Requests per minute<Input aria-label="Provider requests per minute" type="number" inputMode="decimal" min={.01} max={60000} step="any" value={draft.rpm} onChange={event => update("rpm", event.target.value)} placeholder="No limit" /><small>Leave empty for no fixed pacing.</small></label>
              <label>Maximum attempts<Input aria-label="Provider maximum attempts" type="number" inputMode="numeric" min={1} max={10} value={draft.attempts} onChange={event => update("attempts", event.target.value)} /><small>1–10 tries per request, including the first try.</small></label>
              <label>Maximum retry wait (seconds)<Input aria-label="Provider maximum retry wait" type="number" inputMode="numeric" min={1} max={600} value={draft.wait} onChange={event => update("wait", event.target.value)} /><small>1–600 s for pacing and waiting between tries.</small></label></div>
            <p className="settings-help">A service’s requested retry delay still applies with no fixed pacing.</p></section>
            {editing && <section className="system-provider-removal" aria-label="Remove provider">{confirmRemove ? <div className="system-prompt-confirm" role="group" aria-label="Remove provider confirmation"><p>Remove {draft.name}? Its connection and limits will be removed.</p><div><Button type="button" variant="ghost" size="sm" onClick={() => setConfirmRemove(false)}>Keep provider</Button><Button type="button" variant="destructive" size="sm" disabled={disabled || !!removing} onClick={() => { const provider = providers.find(provider => provider.id === draft.id); if (provider) void remove(provider); }}>{removing && <Loader />}Confirm removal</Button></div></div> : <Button type="button" variant="destructive" size="sm" aria-label={`Remove ${draft.name} provider`} onClick={() => setConfirmRemove(true)}>Remove provider</Button>}</section>}
          </fieldset></div>
          {error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}
          <DialogFooter><Button type="button" variant="ghost" disabled={busy || !!removing} onClick={() => { setDraft(null); setError(""); }}>Cancel</Button><Button type="submit" disabled={!valid || disabled || busy || !!removing}>{busy && <Loader />}Save provider</Button></DialogFooter>
        </form>}
      </DialogContent>
    </Dialog>
  </PageSection>;
}
