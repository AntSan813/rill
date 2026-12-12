export const PLAYER_STYLE_IDS = ["cover", "neon", "disc", "lines"] as const;
export type PlayerStyle = typeof PLAYER_STYLE_IDS[number];
export type ListenerPlayerStyle = "station" | PlayerStyle;

export const TRANSITION_SOUND_IDS = ["chime", "ident", "classic", "host"] as const;
export type TransitionSound = typeof TRANSITION_SOUND_IDS[number];
export type LocalTransitionSound = Exclude<TransitionSound, "host">;
export type TransitionStyle = "station" | TransitionSound;

export type Host = {
  id: string;
  name: string;
  role: string;
  personality: string;
  voice: string;
  delivery?: string;
};
export type Article = {
  id: string;
  url: string;
  type?: "post";
  linked_url?: string;
  publisher: string;
  title: string;
  excerpt: string;
  published_at: string;
  retrieved_at: string;
  labels: string[];
  fuller_evidence?: FullerEvidence;
};
export type FullerEvidenceConfig = { enabled: boolean; allowed_hosts: string[]; permission_note: string; article_variant?: "amp" };
export type FullerEvidence = { status: "acquired" | "in_feed" | "not_permitted" | "fetch_failed" | "extraction_failed" | "limit_reached"; source_id?: string; source_version?: number; policy_sha256?: string; url?: string; checked_at?: string; acquired_at?: string; extractor?: string; text?: string; content_sha256?: string; text_sha256?: string; feed_excerpt_sha256?: string; truncated?: boolean; failure_code?: string };
export type Story = {
  origin?: "creator" | "reported" | "editorial_frame";
  id: string;
  title: string;
  summary: string;
  labels: string[];
  sources: Article[];
  version: number;
  development_version?: number;
  change_kind?: string;
  change_reason?: string;
  topic_ids?: string[];
  latest_published_at: string;
  updated_at: string;
  importance: number;
  breaking: boolean;
  latest_segment_id?: string;
  latest_segment_version?: number;
};
export type Turn = {
  host_id: string;
  text: string;
  kind: "fact" | "question" | "commentary";
  source_ids: string[];
};
export type Segment = {
  format?: StationFormat;
  format_reason?: string;
  format_shortlist?: StationFormat[];
  id: string;
  publication_id?: string;
  origin?: "creator" | "reported" | "editorial_frame";
  context?: string;
  references?: Reference[];
  story_references?: StoryDocumentSnapshot[];
  author_kind?: string;
  author_handle?: string;
  script_revision?: number;
  channel_id?: string;
  story_id: string;
  story_version: number;
  development_version?: number;
  title: string;
  mode: "new" | "update" | "recap" | "authored";
  hosts: Host[];
  turns: Turn[];
  sources: Article[];
  reporting_sources?: Article[];
  created_at: string;
  estimated_seconds: number;
  writer: string;
  review: string;
  source_review?: string;
  memories?: {story_id:string;title:string;summary:string;as_of:string;reason:string;sources:Article[]}[];
};
export type ShowItem = {
  coverage?: StationCoverage;
  position: number;
  segment_id: string;
  story_id: string;
  title: string;
  mode: Segment["mode"];
  breaking: boolean;
  bridge_after: Turn[];
  selection?: Selection;
};
export type Show = {
  id: string;
  channel_id: string;
  hosts: Host[];
  created_at: string;
  writer: string;
  items: ShowItem[];
};
export type Channel = {
  settings_version?: number;
  player_style?: PlayerStyle | null;
  transition_sound?: TransitionSound | null;
  brief?: string;
  writing_instructions?: string;
  id: string;
  name: string;
  description: string;
  labels: string[];
  topic_ids?: string[];
  hosts: Host[];
  curation?: CurationSettings;
  owner_id?: string;
  visibility?: "public" | "private" | "community";
  category?: "public" | "my" | "community";
  owned?: boolean;
  can_edit?: boolean;
  source_ids?: string[] | null;
  publication_mode?: "automatic" | "manual";
  source_mode?: "catalog" | "original_only" | "agent_session";
  created_at?: string;
  updated_at?: string;
};
export type StationOptions = { sources: SourceConfig[]; topics: Topic[]; connections: Connection[]; can_catalog_edit?: boolean; can_create_sources?: boolean; owned_source_limit?: number; owned_source_min_interval_minutes?: number; website_min_interval_minutes?: number };
export type CreateStation = { name: string; description: string; visibility: "private" | "community"; topic_ids: string[]; source_ids: string[]; source_mode?: "catalog" | "original_only"; publication_mode?: "automatic" | "manual" };
export type StationPatch = Partial<Pick<CreateStation, "name" | "description" | "visibility" | "publication_mode">> & { player_style?: PlayerStyle | null; transition_sound?: TransitionSound | null; brief?: string; writing_instructions?: string };
export type Reference = { id?: string; title: string; url: string };
export type StoryDocumentReference = { document_id: string; revision: number };
export type StoryDocumentSnapshot = { id: string; revision: number; title: string; markdown: string; references: Reference[]; categories: string[]; created_at: string; updated_at: string };
export type StoryDocumentContent = { title: string; markdown: string; references: Reference[]; categories: string[]; source_identifier?: string; audience: "private" | "community" };
export type StoryDocument = { id: string; origin_station_id: string; external_id: string; revision: number; content: StoryDocumentContent; created_at: string; updated_at: string };
export type CreateStoryDocument = { external_id: string; request_id: string; content: StoryDocumentContent };
export type SaveStoryDocument = { revision: number; request_id: string; content: StoryDocumentContent };
export type CreatorContent = { title: string; context: string; references: Reference[]; story_references?: StoryDocumentReference[]; turns: Turn[] };
export type StoryFrame = {
  id: string; station_id: string; question: string;
  members: { story_id: string; development: number; evidence_revision: number; report_ids: string[]; relationship: string; report_revisions?: { report_id: string; revision: number; evidence_hash: string }[] }[];
};
export type CreatorDraft = {
  id: string; station_id: string; revision: number; origin: "creator" | "reported" | "editorial_frame";
  story_id: string; from_segment_id?: string; story_snapshot: Story; evidence: Article[];
  content: CreatorContent; word_ceiling: number; turn_ceiling: number; source_review?: string; review: string; created_at: string; updated_at: string;
  source_coverage?: StationCoverage;
  group?: StoryFrame;
  copied_story_references?: StoryDocumentSnapshot[];
  copied_reference_audience?: "private" | "community";
  generation?: { generation_id: string; document_id: string; document_revision: number; settings_version: number; writer: { name: string; model: string; mode: string; namespace?: string }; generated_at: string };
};
export type Publication = {
  id: string; station_id: string; segment_id: string; story_id: string; draft_id: string;
  script_revision: number; settings_version: number; predecessor_id?: string; origin: "creator" | "reported" | "editorial_frame";
  author_kind: string; author_handle: string; audience: "private" | "community" | "public";
  review: string; source_review?: string; change_kind: string; development: number;
  coverage_development?: number;
  treatment_epoch: number; correction_epoch: number; correction_review?: string; correction_requested_at?: string;
  correction_reviewed_at?: string; first_eligible_at: string; published_at: string;
  story: Story; hosts: Host[]; superseded_at?: string; withdrawn_at?: string;
  story_references?: StoryDocumentSnapshot[];
  group?: StoryFrame;
};
export type CreatorToken = { id: string; station_id: string; name: string; revision: number; created_at: string; expires_at: string; revoked_at?: string; status?: "active" | "expired" | "revoked" | "invalidated"; allow_generation?: boolean };
export type DraftGenerationRequest = { request_id: string; document_id: string; document_revision: number; settings_version: number };
export type DraftGenerationJob = { id: string; station_id: string; request_id: string; status: "running" | "succeeded" | "failed"; document_id: string; document_revision: number; settings_version: number; created_at: string; updated_at: string; draft?: CreatorDraft; error?: { code: string; message: string } };
export type StationProgrammingEntry = { id: string; publication_id: string; position: number; included: boolean };
export type StationProgramming = { station_id: string; revision: number; entries: StationProgrammingEntry[] };
export type StationProgrammingRequest = { request_id: string; expected_revision: number; action: "enqueue" | "remove" | "reorder"; publication_id?: string; entry_ids?: string[] };
export type CreatorPublication = { publication: Publication; segment: Segment };
export type CoverageKey = {
  station_id: string; story_id: string; development: number; treatment_epoch: number; correction_epoch: number;
};
export type StationCoverage = {
  station_id: string; segment_id: string; publication_id: string; coverage: CoverageKey;
  coverage_id: string; provenance: string; first_eligible_at: string; associated_at?: string; global_development?: number;
};
export type PublishDraft = { revision: number; settings_version: number; request_id: string; change_kind: "style" | "treatment" | "correction"; audience: "private" | "community" };
export type StationFormat = "two_host" | "solo_reporter" | "host_critique" | "quick_take";
export type CurationSettings = { allowed_formats?: StationFormat[]; narrator_host_id?: string; preferred_depth?: "auto" | "brief" | "standard" | "deep"; stories_per_show: number; max_age_hours: number; max_segment_seconds?: number; long_form_seconds?: number; diversity: "balanced" | "priority"; sources?: {publisher:string;weight:number}[] };
export type Selection = { matched_topics:string[];publishers:string[];age_hours:number;reasons:string[];score:{importance:number;relevance:number;freshness:number;coverage:number;mode:number;source_preference:number;diversity_penalty:number;total:number} };
export type StoryJudgment = { fit:boolean;weight:"skip"|"mention"|"segment"|"deep";kind:string;reason:string;model?:string;provider?:string;prompt_version?:string };
export type CurationPreview = { at:string;settings_version:number;curation:CurationSettings;total_stories:number;eligible_stories:number;excluded:{too_old:number;outside_topics:number;future_dated:number;judged?:number};publishers:string[];items:{story_id:string;title:string;mode:Segment["mode"];breaking:boolean;selection:Selection}[];judgments?:{story_id:string;title:string;excluded:boolean;judgment:StoryJudgment}[] };
export type Capabilities = {
  features?: { segment_ratings?: boolean };
  ai_generated: boolean;
  recorded_audio: boolean;
  speech_generation_available?: boolean;
  text: { name: string; model: string; mode: string };
  speech: { name: string; model: string; mode: string };
  memory: string;
};
export type Feed = { name: string; url: string };
// Mirror the server fallback so website schedules remain hourly in older option responses.
export const WEBSITE_MIN_INTERVAL_MINUTES = 60;
// Match the server's bounded editable path pattern.
export const WEBSITE_LINK_PATTERN_MAX_LENGTH = 200;
export type WebsiteConfig = { link_pattern: string };
export type BlueskyConfig = { handle: string };
// Mirror the directory bound so account choices remain useful on a phone.
export const BLUESKY_SEARCH_LIMIT = 8;
// Only free-text name queries use this bound; account identities may be longer.
export const BLUESKY_QUERY_RUNES = 100;
// The optional publisher identity has the same byte bound as the server.
export const SOURCE_PUBLISHER_MAX_BYTES = 120;
// Shared Full article policy permits a small, explicit set of sites.
export const SOURCE_ARTICLE_HOST_LIMIT = 4;
export type SourceConfig = {name:string;publisher?:string;url?:string;id:string;version:number;kind:"rss"|"website"|"bluesky";website?:WebsiteConfig;bluesky?:BlueskyConfig;categories:string[];access:"public"|"paid";enabled:boolean;scope?:"catalog"|"owned";owned?:boolean;can_edit?:boolean;fuller_evidence?:FullerEvidenceConfig};
export type SourceCardState = "healthy" | "failing" | "waiting" | "checking" | "needs_topic" | "paused";
export type SourceActivity = {
  source_id: string;
  health: { state: SourceCardState; last_success?: string; failure?: string };
  items_7d: number;
  latest_at?: string;
  recent: { title: string; url: string; published_at: string }[];
};
export type FeedPreviewItem = { title: string; summary: string; summary_words: number; url: string; linked_url?: string; published_at?: string; full_article_in_feed: boolean; full_article_words: number; article_host_allowed: boolean };
export type SourceAlternative = { kind: SourceConfig["kind"]; url: string; title?: string };
export type SourceDiscovery = { kind: SourceConfig["kind"]; website?: WebsiteConfig; bluesky?: BlueskyConfig; url: string; name: string; items: FeedPreviewItem[]; allowed_hosts?: string[]; alternatives: SourceAlternative[] };
export type SourcePreviewRequest = { url: string; kind?: SourceConfig["kind"] | ""; website?: WebsiteConfig; bluesky?: BlueskyConfig; allowed_hosts?: string[] };
export type SourceCandidate = { kind: "bluesky"; url: string; name: string; handle: string; description: string; verified: boolean; bot: boolean };
export type SourceSearchRequest = { kind: "bluesky"; query: string };
export type Topic = {id:string;version:number;name:string;description:string;keywords:string[];enabled:boolean};
export type Connection = {source_id:string;topic_id:string;version:number;interval_minutes:number;enabled:boolean;last_attempt?:string;last_success?:string;next_due?:string;error?:string;state?:string};
export type FetchRun = {id:number;source_id:string;source_name:string;source_version:number;source_snapshot:SourceConfig;connection_snapshots:Connection[];topic_ids:string[];started_at:string;finished_at?:string;status:string;reports:number;dropped_dates?:number;error?:string};
export type PipelineEvent = {id:number;at:string;kind:string;message:string;source_id?:string;topic_id?:string;report_id?:string;story_id?:string;segment_id?:string;show_id?:string;fetch_id?:number};
export type Pipeline = {at:string;sources:SourceConfig[];topics:Topic[];connections:Connection[];fetches:FetchRun[];events:PipelineEvent[];counts:Record<string,number>;editions:Show[];active_show_id:string;current_edition?:Show|null;news:NewsStatus;production_stopped?:boolean};
/** What moved through the pipeline in the period ending at `to` (GET /v1/admin/pipeline/flow). */
export type PipelineFlow = { from:string;to:string;sources_checked:number;sources_total:number;reports:number;stories_updated:number;segments_made:number;segments_unfinished:number;segments_in_progress:number;unfinished_segments:{story_id:string;title:string;started_at:string}[] };
export type FetchDetail = {run:FetchRun;reports:{report:Article;version:number;story_id?:string}[]};
export type ReportDetail = {report:Article;versions:{version:number;report:Article}[];sources:SourceConfig[];topics:Topic[];story_id?:string;matching?:{status:string;reason:string}};
export type NewsStatus = {
  enabled: boolean;
  refreshing: boolean;
  producing: boolean;
  interval_seconds: number;
  last_attempt?: string;
  last_success?: string;
  next_check?: string;
  feed_errors: (Feed & { error?: string })[];
  error?: string;
  production_error?: string;
  production_block?: string;
  production_retry_at?: string;
};
export type Voice = { id: string; name: string; description: string };
export type VoiceCatalog = { voices: Voice[]; auditions_available: boolean };
export type HostVoice = Pick<Host, "id" | "voice" | "delivery"> & Partial<Pick<Host, "name" | "personality" | "role">>;
export type VoiceAudition = { url: string; hosts: Host[]; turns: Turn[]; description: string };
export type UsageTotals = { requests: number; retries: number; failed_requests: number; unknown_usage: number; unpriced_requests: number; estimated_usd: number; input_tokens: number; output_tokens: number; cached_input_tokens: number; thinking_tokens: number };
export type ModelRate = { provider: string; model: string; namespace: string; input_per_million: number; output_per_million: number; cached_input_per_million: number; source: string };
export type Pricing = { settings: { version: number; tracking_started_at: string; rates: ModelRate[] }; models: { name: string; model: string; namespace: string; role: string; tracking_available: boolean; rate: ModelRate | null }[] };
export type UsageReport = { total: UsageTotals; models: (UsageTotals & {provider: string; model: string; namespace: string})[]; stages: (UsageTotals & {stage: string})[]; days: number; from: string; tracking_started_at: string; recording_failures: number };
export type Entry = { segment: Segment; item?: ShowItem; showId?: string; coverage?: StationCoverage; older?: boolean; audioReady?: boolean; audioKey?: string; audioURL?: string; preparationError?: { code: string; message: string } };
export type Program = { show: Show; entries: Entry[] };
export type StoryDetail = {
  story: Story;
  versions: Story[];
  segments: Segment[];
};
