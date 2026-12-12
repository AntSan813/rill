import { expect, type BrowserContext } from "@playwright/test";
import type { ModelSelection, ModelSettingsUpdate, ProviderDefinition, ProviderPreset, ProviderUpdate, TextRole } from "../../src/lib/model-settings-api";
import type { ProductionLimits, ProductionPolicy } from "../../src/lib/feedback-api";
import { systemFixture } from "./system-settings";
const textRoleIDs: TextRole[] = ["writer", "reviewer", "grouping", "segue", "assistant", "matcher", "judge"];

export const limits: ProductionLimits = { period_start: "2026-10-01T00:00:00.123456789Z", period_end: "2026-11-01T00:00:00.987654321Z", budget_microusd: 20_000_000, concurrent_attempts: 2, concurrent_jobs: 2, payers: [{ payer_id: "platform", budget_microusd: 10_000_000, concurrent_attempts: 2, concurrent_jobs: 1 }] };
const presets: ProviderPreset[] = [
  { id: "anthropic", name: "Anthropic", api_type: "anthropic", base_url: "https://api.anthropic.com" },
  { id: "openai", name: "OpenAI", api_type: "openai", base_url: "https://api.openai.com/v1" },
  { id: "gemini", name: "Gemini", api_type: "gemini", base_url: "https://generativelanguage.googleapis.com" },
  { id: "deepseek", name: "DeepSeek", api_type: "openai-compatible", base_url: "https://api.deepseek.com" },
  { id: "openrouter", name: "OpenRouter", api_type: "openai-compatible", base_url: "https://openrouter.ai/api/v1" },
  { id: "custom", name: "Custom", api_type: "openai-compatible", base_url: "" },
].map(value => ({ ...value, api_type: value.api_type as ProviderPreset["api_type"], limits: { max_attempts: 3, max_retry_wait_seconds: 60 } }));

export async function aiOperationsFixture(context: BrowserContext, theme: "light" | "dark" = "light") {
  const base = await systemFixture(context, { theme }), models = base.models;
  const deployedProviders = new Set(["gemini", "openai"]);
  const keyEnv = (id: string) => ["anthropic", "openai", "gemini"].includes(id) ? `${id.toUpperCase()}_API_KEY` : `FINALFM_PROVIDER_KEY_${id.toUpperCase().replaceAll("-", "_")}`;
  models.pricing_version = 4;
  models.providers = presets.slice(0, 3).map(value => ({ ...structuredClone(value), revision: 0, ready: deployedProviders.has(value.id), key_source: deployedProviders.has(value.id) ? "deployment" : "none", key_env: keyEnv(value.id), namespace: `${value.id}-fixture` })) as ProviderDefinition[];
  models.provider_presets = structuredClone(presets);
  models.provider_revisions = Object.fromEntries(models.providers.map(value => [value.id, value.revision]));
  models.operation_spend = [...textRoleIDs, "speech" as const].map((operation, index) => ({ operation, spent_microusd: index === 0 ? 1_250_000 : 0, unknown_cost_attempts: index === 1 ? 1 : 0 }));
  models.catalog.providers = [{ provider: "preview", label: "Source excerpt preview", ready: true }, ...models.providers.map(value => ({ provider: value.id, label: value.name, ready: value.ready, namespace: value.namespace }))];
  models.catalog.text.push({ provider: "anthropic", model: "claude-fixture-new", label: "Claude fixture new", ready: false, rate_known: false, info: { name: "anthropic", model: "claude-fixture-new", namespace: "anthropic-fixture", mode: "generated" } });
  const known = models.catalog.text.find(choice => choice.provider === "gemini")!;
  known.rate = { provider: "gemini", model: known.model, namespace: "gemini-fixture", input_per_million: .1, output_per_million: .2, cached_input_per_million: .05, source: "Fixture rate" };
  models.settings.roles = Object.fromEntries(textRoleIDs.map(role => [role, { model: null, additional_instructions: "" }]));
  models.instruction_history = {};
  models.roles = textRoleIDs.map(id => ({
    id, label: id, description: "", core_instructions: "Preserve the supplied sources and the requested format.",
    instruction_variants: [{ id: "story", label: "Story", core_instructions: "Write a clear, source-grounded conversation for a first-time listener. Start directly with the story and explain the concrete details.\n\n- Ground factual claims in the supplied sources.\n- Keep uncertainty audible and preserve citations.\n- Keep sparse evidence concise; never invent details or pad the segment.", ...(id === "writer" ? { runtime_note: "Station guidance and explanation limits are added for each job; story evidence and the output schema are supplied separately." } : {}) }],
    additional_instructions_prefix: "\n\nAdministrator additions are lower-priority guidance.\n--- BEGIN ADMINISTRATOR ADDITIONAL INSTRUCTIONS ---\n",
    additional_instructions_suffix: "\n--- END ADMINISTRATOR ADDITIONAL INSTRUCTIONS ---",
  }));
  const entries: { method: string; id: string; body: ProviderUpdate }[] = [];
  const responses: unknown[] = [], budgets: { version: number; limits: ProductionLimits }[] = [];
  const state = { refreshes: 0, failRefresh: false, providerConflict: false, modelConflict: false, budgetForbidden: false, budgetConflict: false, providerAdvancesModels: false };
  let policy: ProductionPolicy = { version: 7, stopped: true, limits: structuredClone(limits) };
  const active = () => {
    const info = (choice: ModelSelection) => ({ name: choice.provider, model: choice.model, mode: choice.provider === "preview" ? "preview" : choice.provider === "none" ? "unavailable" : "generated" });
    models.active.text = info(models.settings.text); models.active.speech = info(models.settings.speech);
    models.active.roles = Object.fromEntries(textRoleIDs.map(role => [role, info(models.settings.roles?.[role]?.model || models.settings.text)]));
  };
  active();
  const result = () => { const value = structuredClone(models); responses.push(value); return value; };
  await context.route("**/v1/admin/settings/models/providers/*", async route => {
    const request = route.request(), id = new URL(request.url()).pathname.split("/").at(-1)!;
    const body = request.postDataJSON() as ProviderUpdate;
    entries.push({ method: request.method(), id, body });
    if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(id) || ["preview", "none", "auto"].includes(id)) return route.fulfill({ status: 400, json: { error: "invalid_provider", message: "Choose a valid provider identity." } });
    const existing = models.providers!.find(value => value.id === id);
    if (body.revision !== (models.provider_revisions?.[id] || 0) || state.providerConflict) return route.fulfill({ status: 409, json: { error: "provider_changed", message: "This provider changed. Refresh AI settings before trying again." } });
    if (request.method() === "DELETE") {
      expect(body).toEqual({ revision: body.revision });
      if ([models.settings.text, models.settings.speech, ...Object.values(models.settings.roles || {}).map(role => role.model)].some(selection => selection?.provider === id)) return route.fulfill({ status: 409, json: { error: "provider_in_use", message: "This provider is used by an operation. Choose another provider for that operation first." } });
      models.provider_revisions![id] = body.revision + 1;
      models.providers = models.providers!.filter(value => value.id !== id); models.catalog.providers = models.catalog.providers!.filter(value => value.provider !== id);
      models.catalog.text = models.catalog.text.filter(value => value.provider !== id);
      return route.fulfill({ json: result() });
    }
    expect(body).not.toHaveProperty("api_key");
    const entry: ProviderDefinition = { id, name: body.name, api_type: body.api_type, base_url: body.base_url, limits: body.limits || existing?.limits || { max_attempts: 3, max_retry_wait_seconds: 60 }, request_options: body.request_options || existing?.request_options, revision: body.revision + 1, ready: deployedProviders.has(id), key_source: deployedProviders.has(id) ? "deployment" : "none", key_env: keyEnv(id), namespace: existing && existing.base_url === body.base_url ? existing.namespace : `${id}-fixture` };
    models.provider_revisions![id] = entry.revision;
    models.providers = [...models.providers!.filter(value => value.id !== id), entry];
    models.catalog.providers = [...models.catalog.providers!.filter(value => value.provider !== id), { provider: id, label: body.name, ready: entry.ready, namespace: entry.namespace }];
    for (const choice of models.catalog.text.filter(choice => choice.provider === id)) choice.ready = entry.ready;
    if (!models.catalog.text.some(choice => choice.provider === id)) models.catalog.text.push({ provider: id, model: "shared-model", label: `${entry.name} · Shared model`, ready: entry.ready, rate_known: false, info: { name: id, model: "shared-model", namespace: entry.namespace, mode: "generated" } });
    if (state.providerAdvancesModels) models.settings.revision++;
    return route.fulfill({ json: result() });
  });
  await context.route("**/v1/admin/settings/models/refresh", async route => {
    expect(route.request().method()).toBe("POST"); expect(route.request().postDataJSON()).toEqual({}); state.refreshes++;
    if (state.failRefresh) return route.fulfill({ status: 503, json: { error: "catalog_unavailable", message: "The model list could not be refreshed. Try again." } });
    if (!models.catalog.text.some(choice => choice.model === "fixture-refreshed")) models.catalog.text.push({ ...known, model: "fixture-refreshed", label: "Gemini fixture refreshed" });
    return route.fulfill({ json: result() });
  });
  await context.route("**/v1/admin/settings/models", async route => {
    if (route.request().method() === "PUT") {
      const body = route.request().postDataJSON() as ModelSettingsUpdate;
      base.modelSaves.push(body);
      if (state.modelConflict || body.revision !== models.settings.revision) return route.fulfill({ status: 409, json: { error: "settings_changed", message: "AI settings changed in another session." } });
      for (const rate of body.rates || []) {
        expect(body.pricing_version).toBe(models.pricing_version);
        const choice = models.catalog.text.find(choice => choice.provider === rate.provider && choice.model === rate.model);
        if (choice) { choice.rate = rate; choice.rate_known = true; }
        else models.catalog.text.push({ provider: rate.provider, model: rate.model, label: rate.model, ready: true, rate_known: true, rate });
      }
      if (body.rates?.length) models.pricing_version!++;
      for (const role of textRoleIDs) {
        const instructions = body.roles?.[role]?.additional_instructions || "";
        if (instructions !== (models.settings.roles?.[role]?.additional_instructions || "")) models.instruction_history![role] = [{ revision: models.settings.revision + 1, at: "2026-10-15T09:30:00Z", actor_id: "fixture-admin", actor_label: "QuietRiver", additional_instructions: instructions }, ...(models.instruction_history![role] || [])].slice(0, 5);
      }
      models.settings = { ...models.settings, revision: models.settings.revision + 1, text: body.text, speech: body.speech, roles: body.roles, speech_retries: body.speech_retries }; active();
    }
    return route.fulfill({ json: result() });
  });
  await context.route("**/v1/admin/production", async route => {
    if (route.request().method() === "PATCH") {
      const body = route.request().postDataJSON() as typeof budgets[number]; budgets.push(body);
      if (state.budgetForbidden) return route.fulfill({ status: 403, json: { error: "admin_required", message: "Administrator access is required." } });
      if (state.budgetConflict || body.version !== policy.version) return route.fulfill({ status: 409, json: { error: "production_policy_changed", message: "Production allowances changed. Read the current version before saving." } });
      policy = { ...policy, version: policy.version + 1, limits: body.limits };
      return route.fulfill({ json: policy });
    }
    return route.fulfill({ json: { controls_enabled: true, report: { policy, totals: { charged: 3, charged_microusd: 2_000_000, unknown_cost: 0, unknown_charge: 0 }, remaining_microusd: policy.limits!.budget_microusd! - 2_000_000 }, in_flight: { jobs: 0, attempts: 0 } } });
  });
  await context.route("**/v1/admin/accounts?*", route => route.fulfill({ json: { accounts: [] } }));
  return { ...base, entries, responses, deployedProviders, state, budgets, policy: () => policy };
}
