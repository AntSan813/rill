import { accountAuthority, isCurrentAccount } from "@/lib/session";
import { ApiError, fetchWithActor, request } from "@/lib/http";
import { referencedError, requestReference } from "@/lib/request-reference";
import type { ModelRate, Voice } from "@/lib/models";

export type ModelSelection = { provider: string; model: string };
export const textRoleIDs = ["writer", "reviewer", "grouping", "segue", "assistant", "matcher", "judge"] as const;
export type TextRole = typeof textRoleIDs[number];
export type RetryOverrides = { max_attempts?: number; request_timeout_seconds?: number };
export type ThinkingEffort = "default" | "none" | "low" | "medium" | "high";
export type RoleSettings = { model?: ModelSelection | null; effort?: ThinkingEffort; additional_instructions: string; retries?: RetryOverrides };
export type ProviderInfo = { name: string; model: string; mode: string; namespace?: string };
export type ProviderChoice = { provider: string; label: string; ready: boolean; unavailable_reason?: string; namespace?: string };
export type ProviderKey = { provider: string; label: string; key_source: "deployment" | "none"; key_env: string; revision: number; base_url?: string; namespace?: string; ready: boolean };
export type ProviderAPIType = "anthropic" | "openai" | "gemini" | "openai-compatible";
export type ProviderLimits = { requests_per_minute?: number; max_attempts: number; max_retry_wait_seconds: number };
export type ProviderRequestOptions = { data_collection?: "deny" | "allow"; zero_data_retention?: boolean };
export type ProviderPreset = { id: string; name: string; api_type: ProviderAPIType; base_url: string; limits: ProviderLimits };
export type ProviderDefinition = ProviderPreset & { revision: number; key_source: "deployment" | "none"; key_env: string; ready: boolean; namespace: string; request_options?: ProviderRequestOptions };
export type ProviderUpdate = { revision: number; name: string; api_type: ProviderAPIType; base_url: string; limits: ProviderLimits; request_options?: ProviderRequestOptions };
export type OperationSpend = { operation: TextRole | "speech"; spent_microusd: number; unknown_cost_attempts: number };
export type InstructionVariant = { id: string; label: string; core_instructions: string; runtime_note?: string };
export type InstructionRevision = { revision: number; at: string; actor_id: string; actor_label: string; additional_instructions: string };
export type RoleDefinition = { id: TextRole; label: string; description: string; core_instructions: string; instruction_variants?: InstructionVariant[]; additional_instructions_prefix?: string; additional_instructions_suffix?: string };
export type VoiceCompatibility = { compatible: boolean; incompatible_stations: { station_id: string; station_name: string; unsupported_voice_ids: string[] }[] };
export type ModelChoice = ModelSelection & { label: string; ready: boolean; unavailable_reason?: string; info?: ProviderInfo; rate_known?: boolean; rate?: ModelRate | null; suggested_rate?: ModelRate | null; supported_parameters?: string[]; output_modalities?: string[]; capabilities_known?: boolean; reasoning?: { supported_efforts?: string[]; effort_selection_known?: boolean; mandatory?: boolean } };
export type ModelSettings = {
  settings: { revision: number; text: ModelSelection; speech: ModelSelection; roles?: Partial<Record<TextRole, RoleSettings>>; speech_retries?: RetryOverrides; updated_at: string };
  active: { text: ProviderInfo; speech: ProviderInfo; roles?: Partial<Record<TextRole, ProviderInfo>> };
  roles?: RoleDefinition[];
  instruction_history?: Partial<Record<TextRole, InstructionRevision[]>>;
  provider_keys?: ProviderKey[];
  providers?: ProviderDefinition[];
  provider_presets?: ProviderPreset[];
  provider_revisions?: Record<string, number>;
  operation_spend?: OperationSpend[];
  pricing_version?: number;
  catalog: { text: ModelChoice[]; speech: (ModelChoice & { voices: Voice[]; voice_compatibility: VoiceCompatibility })[]; providers?: ProviderChoice[] };
  readiness_scope: "local_configuration"; applies_to: "new_jobs";
};
export type ModelSettingsUpdate = { revision: number; text: ModelSelection; speech: ModelSelection; roles?: Record<TextRole, RoleSettings>; speech_retries?: RetryOverrides; allow_incompatible_voices?: boolean; pricing_version?: number; rates?: ModelRate[] };
export class ModelSettingsError extends ApiError {
  constructor(status: number, code: string, message: string, requestId?: string, public compatibility?: VoiceCompatibility) {
    super(status, code, message, requestId);
  }
}
const path = "/v1/admin/settings/models";
const checked = (value: ModelSettings) => {
  if (!Number.isSafeInteger(value?.settings?.revision) || !value?.active?.text || !value?.active?.speech ||
    !Array.isArray(value?.catalog?.text) || !Array.isArray(value?.catalog?.speech)) throw new Error("Production models could not be loaded. Try again.");
  return value;
};
export const modelSettingsAPI = {
  read: (signal: AbortSignal) => request<ModelSettings>(path, { signal }).then(checked),
  saveProvider: (id: string, value: ProviderUpdate, signal: AbortSignal) => request<ModelSettings>(`${path}/providers/${encodeURIComponent(id)}`, { method: "PUT", body: JSON.stringify(value), signal }).then(checked),
  removeProvider: (provider: string, revision: number, signal: AbortSignal) => request<ModelSettings>(`${path}/providers/${encodeURIComponent(provider)}`, { method: "DELETE", body: JSON.stringify({ revision }), signal }).then(checked),
  refresh: (signal: AbortSignal) => request<ModelSettings>(`${path}/refresh`, { method: "POST", body: "{}", signal }).then(checked),
  save: async (value: ModelSettingsUpdate, signal: AbortSignal) => {
    const generation = accountAuthority().generation;
    return fetchWithActor(path, { method: "PUT", body: JSON.stringify(value), signal, accountGeneration: generation }, async response => {
      const body = await response.json();
      if (signal.aborted || !isCurrentAccount(generation)) throw new DOMException("The account changed.", "AbortError");
      if (!response.ok) throw new ModelSettingsError(response.status, body.error || "request_failed", referencedError(body.message || "Production models could not be saved.", response), requestReference(response), body.voice_compatibility);
      return checked(body as ModelSettings);
    });
  },
};
