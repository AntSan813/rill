import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useId, useRef, useState } from "react";
import { ArrowClockwise, Check } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { PageSection } from "@/components/page-header";
import { ModelSearch, modelPrice } from "@/components/model-search";
import { OperationInstructions } from "@/components/operation-instructions";
import { AISelectContent } from "@/components/ai-picker";
import { ProviderKeySettings } from "@/components/provider-key-settings";
import { Select, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { modelSettingsAPI, ModelSettingsError, textRoleIDs, type ModelChoice, type ModelSelection, type ModelSettings, type ProviderChoice, type ProviderDefinition, type ProviderUpdate, type OperationSpend, type RetryOverrides, type RoleSettings, type TextRole, type ThinkingEffort, type VoiceCompatibility } from "@/lib/model-settings-api";
import { formatMicroUSD } from "@/lib/usage-display";
import type { ModelRate } from "@/lib/models";
import "@/components/system-settings.css";

const key = (value: ModelSelection) => JSON.stringify([value.provider, value.model]);
const message = (error: unknown) => error instanceof Error ? error.message : "AI settings could not be saved.";
const descriptions: Record<TextRole, { label: string; description: string }> = {
  writer: { label: "Writer", description: "Writes the conversation." },
  reviewer: { label: "Checker", description: "Checks the conversation against its sources." },
  grouping: { label: "Story grouping", description: "Groups related stories into a storyline." },
  segue: { label: "Segues", description: "Writes the brief transition between stories." },
  assistant: { label: "Station assistant", description: "Helps set up a station." },
  matcher: { label: "Story matching", description: "Finds the story a new report belongs to." },
  judge: { label: "Story judge", description: "Decides if and how long a story airs." },
};
type ModelDraft = { kind: "default" | "catalog" | "custom"; provider: string; model: string };
type RetryDraft = { attempts: string; timeout: string };
type RoleDraft = { model: ModelDraft; effort: ThinkingEffort; instructions: string; retries: RetryDraft };
type PriceDraft = { input: string; output: string; cached: string };
type UnpricedModel = ModelSelection & { namespace: string; label: string; suggestedRate?: ModelRate | null };
const rateKey = (value: ModelSelection & { namespace: string }) => JSON.stringify([value.provider, value.model, value.namespace]);
const validPrice = (value: PriceDraft | undefined) => !!value && [value.input, value.output, value.cached].every(amount => amount.trim() !== "" && Number.isFinite(Number(amount)) && Number(amount) >= 0);
const modelDraft = (value: ModelSelection | null | undefined, catalog: ModelChoice[]): ModelDraft => value
  ? { kind: catalog.some(choice => key(choice) === key(value)) ? "catalog" : "custom", ...value }
  : { kind: "default", provider: "", model: "" };
const modelSelection = (value: ModelDraft): ModelSelection | null => value.kind === "default" ? null : { provider: value.provider, model: value.model.trim() };
const retryDraft = (value?: RetryOverrides): RetryDraft => ({ attempts: value?.max_attempts == null ? "" : String(value.max_attempts), timeout: value?.request_timeout_seconds == null ? "" : String(value.request_timeout_seconds) });
const retrySettings = (value: RetryDraft): RetryOverrides | undefined => value.attempts.trim() || value.timeout.trim() ? { ...(value.attempts.trim() ? { max_attempts: Number(value.attempts) } : {}), ...(value.timeout.trim() ? { request_timeout_seconds: Number(value.timeout) } : {}) } : undefined;
const validRetry = (value: RetryDraft) => [[value.attempts, 10], [value.timeout, 600]].every(([text, maximum]) => !String(text).trim() || Number.isInteger(Number(text)) && Number(text) >= 1 && Number(text) <= Number(maximum));
const roleDrafts = (value: ModelSettings): Record<TextRole, RoleDraft> => Object.fromEntries(textRoleIDs.map(role => [role, {
  model: modelDraft(value.settings.roles?.[role]?.model, value.catalog.text), instructions: value.settings.roles?.[role]?.additional_instructions || "",
  retries: retryDraft(value.settings.roles?.[role]?.retries),
  effort: value.settings.roles?.[role]?.effort || "default",
}])) as Record<TextRole, RoleDraft>;
const roleSettings = (value: Record<TextRole, RoleDraft>): Record<TextRole, RoleSettings> => Object.fromEntries(textRoleIDs.map(role => [role, {
  model: modelSelection(value[role].model), additional_instructions: value[role].instructions, retries: retrySettings(value[role].retries),
  ...(value[role].effort !== "default" ? { effort: value[role].effort } : {}),
}])) as Record<TextRole, RoleSettings>;
const savedSelections = (value: ModelSettings) => ({ text: value.settings.text, speech: value.settings.speech, roles: roleSettings(roleDrafts(value)), speech_retries: retrySettings(retryDraft(value.settings.speech_retries)) });
const providerChoices = (catalog: ModelChoice[], definitions?: ProviderDefinition[]): ProviderChoice[] => [...new Set(catalog.map(choice => choice.provider))].map(provider => {
  const choices = catalog.filter(choice => choice.provider === provider), configured = choices.find(choice => choice.ready), example = configured || choices[0];
  return { provider, label: definitions?.find(entry => entry.id === provider)?.name || (provider === "openai" ? "OpenAI" : provider === "gemini" ? "Gemini" : provider === "anthropic" ? "Anthropic" : provider === "openai-compatible" ? "OpenAI compatible" : provider), ready: !!configured, unavailable_reason: example.unavailable_reason };
});
const validModel = (value: ModelDraft, catalog: ModelChoice[], providers: ProviderChoice[]) => value.kind === "default" || (value.kind === "catalog"
  ? !!catalog.find(choice => key(choice) === key(value))?.ready
  : !!providers.find(choice => choice.provider === value.provider)?.ready && /^\S{1,200}$/.test(value.model.trim()));

function ModelPicker({ label, value, catalog, providers, disabled, inherited, spend, showSpend, effort, onEffortChange, onChange }: {
  label: string; value: ModelDraft; catalog: ModelChoice[]; providers: ProviderChoice[]; disabled: boolean; inherited?: ModelSelection | null; spend?: OperationSpend; showSpend?: boolean; effort?: ThinkingEffort; onEffortChange?: (next: ThinkingEffort) => void; onChange: (next: ModelDraft) => void;
}) {
  const customProviders = providers.filter(choice => choice.provider !== "preview" && choice.provider !== "none");
  const selected = value.kind === "default" ? "default" : value.kind === "custom" ? "custom" : key(value);
  const resolved = modelSelection(value) || inherited, choice = resolved && catalog.find(item => key(item) === key(resolved));
  const name = choice?.label || resolved?.model || "Choose a model";
  const selectedLabel = value.kind === "default" ? `Same as default · ${name}` : value.kind === "custom" ? value.model || "Custom model…" : name;
  const ready = value.kind === "default" || (value.kind === "custom" ? providers.find(item => item.provider === value.provider)?.ready : choice?.ready);
  const unknownRate = resolved && !["preview", "none"].includes(resolved.provider) && (choice ? choice.rate_known === false : true);
  const price = choice ? modelPrice(choice) : unknownRate ? "Price needed" : "";
  return <div className="system-ai-picker">
    <ModelSearch label={label} selected={selected} selectedLabel={selectedLabel} catalog={catalog} providers={providers} disabled={disabled} inherited={inherited !== undefined} custom={customProviders.length > 0} onSelect={next => {
      if (next === "default") onChange({ kind: "default", provider: "", model: "" });
      else if (next === "custom") onChange({ kind: "custom", provider: customProviders.find(choice => choice.provider === value.provider && choice.ready)?.provider || customProviders.find(choice => choice.ready)?.provider || "", model: value.model });
      else { const choice = catalog.find(item => key(item) === next); if (choice) onChange({ kind: "catalog", provider: choice.provider, model: choice.model }); }
    }} />
    <p className="system-ai-meta">{price || (resolved && ["preview", "none"].includes(resolved.provider) ? "No provider request" : "Price unavailable")}{showSpend && <> · <span>Spent this week {spend ? formatMicroUSD(spend.spent_microusd) : "Unavailable"}</span></>}</p>
    {!!spend?.unknown_cost_attempts && <small className="system-ai-unknown">{spend.unknown_cost_attempts} {spend.unknown_cost_attempts === 1 ? "attempt has" : "attempts have"} unknown cost.</small>}
    {value.kind === "custom" && <div className="system-ai-custom">
      <label>Provider<Select value={value.provider} disabled={disabled} onValueChange={provider => onChange({ ...value, provider })}><SelectTrigger aria-label={`${label} provider`}><SelectValue placeholder="Choose a provider" /></SelectTrigger><AISelectContent>{customProviders.map(choice => <SelectItem key={choice.provider} value={choice.provider} disabled={!choice.ready}>{choice.label}{choice.ready ? "" : " · Needs a key"}</SelectItem>)}</AISelectContent></Select></label>
      <label>Model ID<Input aria-label={`${label} model ID`} title={value.model} value={value.model} maxLength={200} disabled={disabled} autoComplete="off" spellCheck={false} placeholder="Enter a model ID" onChange={event => onChange({ ...value, model: event.target.value })} /></label>
    </div>}
    {!ready && <p className="settings-help">{choice?.unavailable_reason || providers.find(choice => choice.provider === value.provider)?.unavailable_reason || "Select a configured model."}</p>}
    {unknownRate && <p className="system-ai-rate"><a href="#selected-model-prices">Enter a price below</a></p>}
    {effort && onEffortChange && <div className="system-ai-effort"><label>Thinking effort<Select value={effort} disabled={disabled} onValueChange={next => onEffortChange(next as ThinkingEffort)}><SelectTrigger aria-label={`${label} thinking effort`}><SelectValue /></SelectTrigger><AISelectContent>{(["default", "none", "low", "medium", "high"] as const).map(level => <SelectItem key={level} value={level}>{level[0].toUpperCase() + level.slice(1)}</SelectItem>)}</AISelectContent></Select></label><p className="settings-help">Default uses the model’s normal thinking. Lower effort can reduce time and cost. Some models require thinking.</p></div>}
  </div>;
}

function OperationRetries({ label, value, provider, disabled, onChange }: { label: string; value: RetryDraft; provider?: ProviderDefinition; disabled: boolean; onChange: (value: RetryDraft) => void }) {
  const [open, setOpen] = useState(false), id = useId();
  return <div className="system-ai-retries"><Button type="button" variant="ghost" size="sm" aria-label={`${label} retries`} aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>Retries{(value.attempts || value.timeout) && <span className="system-ai-customized">Customized</span>}</Button>
    {open && <div id={id} className="system-ai-retry-panel"><div className="system-ai-retry-fields"><label>Maximum attempts<Input aria-label={`${label} maximum attempts`} type="number" min={1} max={10} inputMode="numeric" value={value.attempts} placeholder={provider ? `Default (${provider.limits.max_attempts})` : "Provider default"} disabled={disabled} onChange={event => onChange({ ...value, attempts: event.target.value })} /></label>
      <label>Request timeout (seconds)<Input aria-label={`${label} request timeout`} type="number" min={1} max={600} inputMode="numeric" value={value.timeout} placeholder="Default timeout" disabled={disabled} onChange={event => onChange({ ...value, timeout: event.target.value })} /></label></div>
    <p className="settings-help">Leave empty to use defaults. {provider ? `Up to ${provider.limits.max_retry_wait_seconds} s of retry waiting.` : "Retry waiting follows the provider’s limits."}</p></div>}
  </div>;
}

function SelectedModelPrices({ models, prices, disabled, onChange }: {
  models: UnpricedModel[]; prices: Record<string, PriceDraft>; disabled: boolean;
  onChange: (model: UnpricedModel, field: keyof PriceDraft, amount: string) => void;
}) {
  if (!models.length) return null;
  return <section className="system-ai-prices" id="selected-model-prices" aria-label="Prices for selected models">
    <h3>Prices for selected models</h3><p>Enter USD per million tokens before saving. These rates apply to future requests.</p>
    {models.map(model => <div className="system-ai-price" key={rateKey(model)}>
      <h4>{model.label}</h4><div>{([["input", "Input"], ["output", "Output"], ["cached", "Cached input"]] as const).map(([field, label]) => <label key={field}>{label}
        <Input type="number" min="0" step="any" inputMode="decimal" aria-label={`${model.label} ${label.toLowerCase()} price`} value={prices[rateKey(model)]?.[field] || ""} disabled={disabled} placeholder="0.00" onChange={event => onChange(model, field, event.target.value)} />
      </label>)}</div>
      {model.suggestedRate && <div className="system-ai-price-suggestion"><p className="settings-help">Catalog suggestion: ${model.suggestedRate.input_per_million} input · ${model.suggestedRate.output_per_million} output · ${model.suggestedRate.cached_input_per_million} cached per million tokens. Uses the highest listed tier or time-based rate. Confirm the prices before saving.</p><Button type="button" variant="outline" size="sm" disabled={disabled} aria-label={`Use suggested prices for ${model.label}`} onClick={() => { onChange(model, "input", String(model.suggestedRate!.input_per_million)); onChange(model, "output", String(model.suggestedRate!.output_per_million)); onChange(model, "cached", String(model.suggestedRate!.cached_input_per_million)); }}>Use suggested prices</Button></div>}
      {!model.namespace && <p>Reload AI settings to load this provider’s pricing identity.</p>}
    </div>)}
  </section>;
}

export function ProductionModelSettings({ onSaved }: { onSaved: () => void }) {
  const [value, setValue] = useState<ModelSettings | null>(null), [text, setText] = useState<ModelDraft | null>(null), [speech, setSpeech] = useState<ModelDraft | null>(null), [roles, setRoles] = useState<Record<TextRole, RoleDraft> | null>(null);
  const [loading, setLoading] = useState(true), [saving, setSaving] = useState(false), [error, setError] = useState(""), [notice, setNotice] = useState("");
  const [conflict, setConflict] = useState(false), [acknowledged, setAcknowledged] = useState(false), [compatibility, setCompatibility] = useState<VoiceCompatibility | null>(null), [retry, setRetry] = useState(0);
  const [providerBusy, setProviderBusy] = useState(false), [refreshing, setRefreshing] = useState(false), [prices, setPrices] = useState<Record<string, PriceDraft>>({});
  const [promptRole, setPromptRole] = useState<TextRole | null>(null);
  const promptTrigger = useRef<HTMLElement | null>(null);
  const [speechRetries, setSpeechRetries] = useState<RetryDraft>(retryDraft());
  const busy = loading || saving || providerBusy;
  const mutation = useRef<AbortController | null>(null);
  useEffect(() => () => mutation.current?.abort(), []);
  const accept = (next: ModelSettings) => {
    setValue(next); setText(modelDraft(next.settings.text, next.catalog.text)); setSpeech(modelDraft(next.settings.speech, next.catalog.speech)); setRoles(roleDrafts(next)); setSpeechRetries(retryDraft(next.settings.speech_retries)); setAcknowledged(false); setCompatibility(null); setConflict(false); setPrices({});
  };
  useEffect(() => {
    const controller = new AbortController(); setLoading(true);
    void modelSettingsAPI.read(controller.signal).then(next => { if (!controller.signal.aborted) { accept(next); setError(""); } })
      .catch(error => { if (!controller.signal.aborted) setError(message(error)); }).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [retry]);
  const textProviders = value?.catalog.providers || providerChoices(value?.catalog.text || [], value?.providers), speechProviders = providerChoices(value?.catalog.speech || [], value?.providers);
  const textSelection = text && modelSelection(text), speechSelection = speech && modelSelection(speech);
  const speechChoice = value?.catalog.speech.find(choice => speechSelection && key(choice) === key(speechSelection));
  const affected = (compatibility || speechChoice?.voice_compatibility || value?.catalog.speech.find(choice => choice.provider === speechSelection?.provider)?.voice_compatibility)?.incompatible_stations || [];
  const selectedModels = [textSelection, speechSelection, ...textRoleIDs.map(role => roles && modelSelection(roles[role].model))].filter((selection): selection is ModelSelection => !!selection && !["preview", "none"].includes(selection.provider) && /^\S{1,200}$/.test(selection.model));
  const unpriced = [...new Map(selectedModels.flatMap(selection => {
    const choice = [...(value?.catalog.text || []), ...(value?.catalog.speech || [])].find(choice => key(choice) === key(selection));
    if (choice && choice.rate_known !== false) return [];
    const namespace = choice?.info?.namespace || choice?.rate?.namespace || value?.providers?.find(provider => provider.id === selection.provider)?.namespace || value?.provider_keys?.find(provider => provider.provider === selection.provider)?.namespace || value?.catalog.providers?.find(provider => provider.provider === selection.provider)?.namespace || "";
    const providerName = value?.providers?.find(provider => provider.id === selection.provider)?.name || value?.catalog.providers?.find(provider => provider.provider === selection.provider)?.label || selection.provider;
    const model = { ...selection, namespace, label: choice?.label || `${providerName} · ${selection.model}`, suggestedRate: choice?.suggested_rate };
    return [[rateKey(model), model] as const];
  })).values()] satisfies UnpricedModel[];
  const pricesValid = unpriced.every(model => !!model.namespace && validPrice(prices[rateKey(model)]));
  const valid = !!value && !!text && !!speech && !!roles && validModel(text, value.catalog.text, textProviders) && validModel(speech, value.catalog.speech, speechProviders)
    && textRoleIDs.every(role => validModel(roles[role].model, value.catalog.text, textProviders) && roles[role].instructions.length <= 2000 && validRetry(roles[role].retries)) && validRetry(speechRetries) && (!affected.length || acknowledged) && pricesValid;
  const changed = !!value && !!roles && (JSON.stringify({ text: textSelection, speech: speechSelection, roles: roleSettings(roles), speech_retries: retrySettings(speechRetries) }) !== JSON.stringify(savedSelections(value)) || unpriced.some(model => !!prices[rateKey(model)]));
  const edited = () => { setError(""); setNotice(""); };
  // Provider saves can advance recording history without changing the editable settings.
  const updateCatalog = (next: ModelSettings) => setValue(previous => previous ? { ...next, settings: JSON.stringify(savedSelections(next)) === JSON.stringify(savedSelections(previous)) ? next.settings : previous.settings } : next);
  const providerMutation = async (id: string, update?: ProviderUpdate, provider?: ProviderDefinition) => {
    const controller = new AbortController(); mutation.current = controller; setProviderBusy(true); edited();
    try {
      const next = update ? await modelSettingsAPI.saveProvider(id, update, controller.signal) : await modelSettingsAPI.removeProvider(id, provider!.revision, controller.signal);
      if (!controller.signal.aborted) { updateCatalog(next); onSaved(); }
    } finally { if (!controller.signal.aborted) setProviderBusy(false); }
  };
  const refreshSettings = async () => {
    const controller = new AbortController(); mutation.current = controller; setProviderBusy(true); setRefreshing(true); edited();
    try {
      const next = await modelSettingsAPI.refresh(controller.signal);
      if (!controller.signal.aborted) {
        if (changed && !conflict) updateCatalog(next); else accept(next);
        setNotice("AI settings refreshed.");
      }
    }
    catch (error) { if (!controller.signal.aborted) setError(message(error)); }
    finally { if (!controller.signal.aborted) { setProviderBusy(false); setRefreshing(false); } }
  };
  const save = async () => {
    if (!value || !textSelection || !speechSelection || !roles || !valid || busy || conflict) return;
    const controller = new AbortController(); mutation.current = controller; setSaving(true); setError(""); setNotice("");
    try {
      const rates: ModelRate[] = unpriced.map(model => ({ provider: model.provider, model: model.model, namespace: model.namespace, input_per_million: Number(prices[rateKey(model)].input), output_per_million: Number(prices[rateKey(model)].output), cached_input_per_million: Number(prices[rateKey(model)].cached), source: "Custom rate" }));
      const next = await modelSettingsAPI.save({ revision: value.settings.revision, text: textSelection, speech: speechSelection, roles: roleSettings(roles), speech_retries: retrySettings(speechRetries) || {}, ...(rates.length ? { pricing_version: value.pricing_version, rates } : {}), ...(acknowledged ? { allow_incompatible_voices: true } : {}) }, controller.signal);
      if (!controller.signal.aborted) { accept(next); setNotice("AI settings saved for new jobs."); onSaved(); }
    } catch (error) { if (!controller.signal.aborted) { setError(message(error)); setConflict(error instanceof ModelSettingsError && ["settings_changed", "pricing_changed"].includes(error.code)); if (error instanceof ModelSettingsError && error.compatibility) { setCompatibility(error.compatibility); setAcknowledged(false); } } }
    finally { if (!controller.signal.aborted) setSaving(false); }
  };
  return <><PageSection className="system-ai-settings" title="Operations" description="Choose the provider and model for each operation. Changes apply to new work." actions={<Button variant="outline" size="sm" aria-label="Refresh AI settings" disabled={busy} onClick={() => void refreshSettings()}>{refreshing ? <Loader /> : <ArrowClockwise />}Refresh</Button>}>
    {loading && !value && <p className="settings-help" role="status"><Loader /> Loading AI settings</p>}
    {value && text && speech && roles && <form onSubmit={event => { event.preventDefault(); void save(); }}>
      <div className="system-ai-defaults"><div><h3>Default text model</h3><p className="settings-help">Used by operations set to Same as default.</p></div><ModelPicker label="Default text" value={text} catalog={value.catalog.text} providers={textProviders} disabled={busy} onChange={next => { setText(next); edited(); }} /></div>
      <div className="system-ai-rows">
        {textRoleIDs.map(role => {
          const { label, description } = descriptions[role], draft = roles[role];
          return <div className="system-ai-row" data-role={role} key={role}>
            <div className="system-ai-label"><h3>{label}</h3><p>{description}</p></div>
            <ModelPicker label={label} value={draft.model} effort={draft.effort} onEffortChange={effort => { setRoles(previous => previous && ({ ...previous, [role]: { ...previous[role], effort } })); edited(); }} catalog={value.catalog.text} providers={textProviders} inherited={textSelection} disabled={busy} spend={value.operation_spend?.find(item => item.operation === role)} showSpend onChange={next => { setRoles(previous => previous && ({ ...previous, [role]: { ...previous[role], model: next } })); edited(); }} />
            <div className="system-ai-row-actions"><Button type="button" variant="ghost" size="sm" aria-label={`${label} instructions`} onClick={event => { promptTrigger.current = event.currentTarget; setPromptRole(role); }}>Instructions{draft.instructions && <span className="system-ai-customized">Customized</span>}</Button>
              <OperationRetries label={label} value={draft.retries} provider={value.providers?.find(provider => provider.id === (modelSelection(draft.model) || textSelection)?.provider)} disabled={busy} onChange={retries => { setRoles(previous => previous && ({ ...previous, [role]: { ...previous[role], retries } })); edited(); }} /></div>
          </div>;
        })}
        <div className="system-ai-row" data-role="speech"><div className="system-ai-label"><h3>Host voices</h3><p>Records the hosts’ conversations.</p></div><ModelPicker label="Host voices" value={speech} catalog={value.catalog.speech} providers={speechProviders} disabled={busy} spend={value.operation_spend?.find(item => item.operation === "speech")} showSpend onChange={next => { setSpeech(next); setAcknowledged(false); setCompatibility(null); edited(); }} /><div className="system-ai-row-actions"><OperationRetries label="Host voices" value={speechRetries} provider={value.providers?.find(provider => provider.id === speechSelection?.provider)} disabled={busy} onChange={retries => { setSpeechRetries(retries); edited(); }} /></div></div>
      </div>
      <SelectedModelPrices models={unpriced} prices={prices} disabled={busy} onChange={(model, field, amount) => { setPrices(previous => ({ ...previous, [rateKey(model)]: { ...(previous[rateKey(model)] || { input: "", output: "", cached: "" }), [field]: amount } })); edited(); }} />
      <details className="system-model-catalog"><summary>Supported models and voices</summary><ul>{(["text", "speech"] as const).flatMap(role => value.catalog[role].map(choice => <li key={`${role}:${key(choice)}`}><strong>{choice.label}</strong><span>{choice.ready ? "Configured" : choice.unavailable_reason || "Server configuration is unavailable."}{"voices" in choice && choice.voices.length > 0 ? ` · ${choice.voices.map(voice => voice.name).join(", ")}` : ""}</span></li>))}</ul></details>
      {!!affected.length && <div className="system-compatibility" role="note"><h3>Review station voices</h3><p>These stations use voices this model cannot render.</p><ul>{affected.map(station => <li key={station.station_id}><strong>{station.station_name || station.station_id}</strong><span>{station.unsupported_voice_ids.join(", ")}</span></li>)}</ul><label className="system-checkbox"><input type="checkbox" checked={acknowledged} disabled={busy} onChange={event => setAcknowledged(event.target.checked)} /><span>Allow this change. Owners will need compatible voices for new recordings.</span></label></div>}
      <div className="system-setting-actions"><p className="settings-help">{changed ? "Unsaved changes" : "All changes saved."}</p><Button type="submit" disabled={!changed || !valid || busy || conflict}>{saving && <Loader />}Save AI settings</Button></div>
    </form>}
    {notice && <p className="voice-saved" role="status"><Check />{notice}</p>}
    {error && <p className="voice-form-error" role="alert">{error}{conflict && <span> Your unsaved choices are retained. Reload to replace them with current settings.</span>}{!value && <Button variant="ghost" disabled={loading} onClick={() => setRetry(value => value + 1)}>Retry AI settings</Button>}<ReportProblemButton fromError /></p>}
  </PageSection>{value && roles && <OperationInstructions role={promptRole} label={promptRole ? descriptions[promptRole].label : ""} definition={value.roles?.find(item => item.id === promptRole)} instructions={promptRole ? roles[promptRole].instructions : ""} savedInstructions={promptRole ? value.settings.roles?.[promptRole]?.additional_instructions || "" : ""} history={promptRole ? value.instruction_history?.[promptRole] : undefined} busy={busy} changed={changed} canSave={!!changed && valid && !busy && !conflict} error={error ? `${error}${conflict ? " Your unsaved choices are retained. Close this panel and refresh AI settings to load current settings." : ""}` : ""} notice={notice} returnFocus={promptTrigger.current} onClose={() => setPromptRole(null)} onSave={() => void save()} onChange={instructions => { if (promptRole) { setRoles(previous => previous && ({ ...previous, [promptRole]: { ...previous[promptRole], instructions } })); edited(); } }} />}{value && <ProviderKeySettings providers={value.providers || []} presets={value.provider_presets || []} reservedIDs={Object.keys(value.provider_revisions || {})} disabled={busy} selections={{ text: value.settings.text, speech: value.settings.speech, roles: value.settings.roles }} onSave={(id, update) => providerMutation(id, update)} onRemove={provider => providerMutation(provider.id, undefined, provider)} />}</>;
}
