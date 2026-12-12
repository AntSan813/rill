-- Frozen initialized main schema at 5cdffcd70b0b0faec7f603a229481693ae37009b.
-- Created with Store.Open and EnsureListenerSchema using only default fixture data.
-- Preserve stored SQL and rows; do not regenerate this baseline from modified code.
BEGIN TRANSACTION;
CREATE TABLE account_actions(
id INTEGER PRIMARY KEY AUTOINCREMENT, actor_id TEXT NOT NULL, account_id TEXT NOT NULL REFERENCES accounts(id),
action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL, revision INTEGER NOT NULL);
CREATE TABLE account_grant_revisions(
account_id TEXT NOT NULL REFERENCES accounts(id), revision INTEGER NOT NULL, id TEXT NOT NULL, tier TEXT NOT NULL,
starts_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT, PRIMARY KEY(account_id,revision));
CREATE TABLE account_grants(
id TEXT PRIMARY KEY, account_id TEXT UNIQUE NOT NULL REFERENCES accounts(id), tier TEXT NOT NULL CHECK(tier IN ('free','creator','studio')),
starts_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT, revision INTEGER NOT NULL);
CREATE TABLE account_invitations(
id TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id), token_hash TEXT UNIQUE NOT NULL,
tier TEXT NOT NULL CHECK(tier IN ('free','creator','studio')), duration_days INTEGER NOT NULL CHECK(duration_days BETWEEN 1 AND 365),
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, accepted_at TEXT, revoked_at TEXT, revision INTEGER NOT NULL);
CREATE TABLE account_login_codes(
code_hash TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id),
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, consumed_at TEXT);
CREATE TABLE account_password_resets(
token_hash TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id), credential_version INTEGER NOT NULL,
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, consumed_at TEXT, revoked_at TEXT);
CREATE TABLE account_sessions(
session_hash TEXT PRIMARY KEY, account_id TEXT NOT NULL REFERENCES accounts(id),
created_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT);
CREATE TABLE account_traffic_flags(
account_id TEXT PRIMARY KEY REFERENCES accounts(id), test_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)));
CREATE TABLE accounts(
id TEXT PRIMARY KEY, listener_id TEXT UNIQUE NOT NULL, handle TEXT NOT NULL,
role TEXT NOT NULL CHECK(role IN ('listener','admin')), active INTEGER NOT NULL,
created_at TEXT NOT NULL, revoked_at TEXT, email TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', revision INTEGER NOT NULL DEFAULT 1, base_tier TEXT NOT NULL DEFAULT 'studio', activated_at TEXT, password_hash TEXT NOT NULL DEFAULT '', credential_version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE agent_report_events(
station_id TEXT NOT NULL,event_id TEXT NOT NULL,work_item_id TEXT NOT NULL,development_id TEXT NOT NULL,
substantive_hash TEXT NOT NULL,development INTEGER NOT NULL,meaningful INTEGER NOT NULL CHECK(meaningful IN (0,1)),
report_id TEXT NOT NULL UNIQUE REFERENCES articles(id),payload_hash TEXT NOT NULL,data TEXT NOT NULL,
PRIMARY KEY(station_id,event_id),FOREIGN KEY(station_id,work_item_id) REFERENCES agent_work_items(station_id,work_item_id));
CREATE TABLE agent_station_batches(
station_id TEXT NOT NULL REFERENCES agent_station_integrations(station_id),request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL,received_at TEXT NOT NULL,data TEXT NOT NULL,PRIMARY KEY(station_id,request_id));
CREATE TABLE agent_station_integrations(
station_id TEXT PRIMARY KEY REFERENCES channels(id),owner_id TEXT NOT NULL,revision INTEGER NOT NULL,
require_account INTEGER NOT NULL CHECK(require_account IN (0,1)),credential_hash TEXT NOT NULL DEFAULT '',data TEXT NOT NULL);
CREATE TABLE agent_work_items(
station_id TEXT NOT NULL REFERENCES agent_station_integrations(station_id),work_item_id TEXT NOT NULL,
story_id TEXT NOT NULL UNIQUE,current_event_id TEXT NOT NULL DEFAULT '',PRIMARY KEY(station_id,work_item_id));
CREATE TABLE articles(id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, data TEXT NOT NULL, UNIQUE(acquisition_scope,url));
CREATE TABLE audition_access(
audio_key TEXT NOT NULL, account_id TEXT NOT NULL REFERENCES accounts(id),
channel_id TEXT NOT NULL REFERENCES channels(id), PRIMARY KEY(audio_key,account_id,channel_id));
CREATE TABLE catalog_meta(id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TABLE channel_playout(channel_id TEXT PRIMARY KEY, show_id TEXT NOT NULL REFERENCES shows(id));
CREATE TABLE channel_topics(channel_id TEXT NOT NULL REFERENCES channels(id), topic_id TEXT NOT NULL REFERENCES topics(id), PRIMARY KEY(channel_id,topic_id));
CREATE TABLE channels(id TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE creator_draft_generations(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id), owner_id TEXT NOT NULL,
account_id TEXT NOT NULL, credential_version INTEGER NOT NULL,
request_id TEXT NOT NULL, payload_hash TEXT NOT NULL, data TEXT NOT NULL,
channel_data TEXT NOT NULL, document_data TEXT NOT NULL, UNIQUE(station_id,request_id));
CREATE TABLE creator_draft_operations(
station_id TEXT NOT NULL REFERENCES channels(id), request_id TEXT NOT NULL, payload_hash TEXT NOT NULL,
draft_id TEXT NOT NULL REFERENCES creator_drafts(id), revision INTEGER NOT NULL, data TEXT NOT NULL,
PRIMARY KEY(station_id,request_id));
CREATE TABLE creator_drafts(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id), owner_id TEXT NOT NULL,
revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL);
CREATE TABLE creator_publish_operations(
station_id TEXT NOT NULL REFERENCES channels(id), request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL, publication_id TEXT NOT NULL REFERENCES station_publications(id),
PRIMARY KEY(station_id,request_id));
CREATE TABLE creator_station_tokens(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
account_id TEXT NOT NULL REFERENCES accounts(id), credential_version INTEGER NOT NULL,
token_hash TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
revision INTEGER NOT NULL CHECK(revision>=1), created_at TEXT NOT NULL,
expires_at TEXT NOT NULL, revoked_at TEXT, allow_generation INTEGER NOT NULL DEFAULT 0 CHECK(allow_generation IN (0,1)));
CREATE TABLE creator_story_document_operations(
owner_id TEXT NOT NULL, request_id TEXT NOT NULL, payload_hash TEXT NOT NULL,
document_id TEXT NOT NULL, revision INTEGER NOT NULL,
PRIMARY KEY(owner_id,request_id),
FOREIGN KEY(document_id,revision) REFERENCES creator_story_document_revisions(document_id,revision));
CREATE TABLE creator_story_document_revisions(
document_id TEXT NOT NULL REFERENCES creator_story_documents(id), revision INTEGER NOT NULL CHECK(revision>=1),
data TEXT NOT NULL, PRIMARY KEY(document_id,revision));
CREATE TABLE creator_story_documents(
id TEXT PRIMARY KEY, owner_id TEXT NOT NULL,
origin_station_id TEXT NOT NULL REFERENCES channels(id), external_id TEXT NOT NULL,
revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL,
UNIQUE(owner_id,external_id));
CREATE TABLE feedback_reports(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
segment_id TEXT NOT NULL REFERENCES segments(id), submitter_key TEXT NOT NULL,
request_id TEXT NOT NULL, payload_hash TEXT NOT NULL, created_at TEXT NOT NULL,
revision INTEGER NOT NULL, status TEXT NOT NULL CHECK(status IN ('open','resolved')),
resolved_at TEXT, data TEXT NOT NULL, UNIQUE(submitter_key,station_id,request_id));
CREATE TABLE fetch_reports(fetch_id INTEGER NOT NULL REFERENCES fetch_runs(id), report_id TEXT NOT NULL, report_version INTEGER NOT NULL, PRIMARY KEY(fetch_id,report_id), FOREIGN KEY(report_id,report_version) REFERENCES report_versions(report_id,version));
CREATE TABLE fetch_runs(id INTEGER PRIMARY KEY AUTOINCREMENT, source_id TEXT NOT NULL REFERENCES sources(id), data TEXT NOT NULL);
CREATE TABLE frame_assessments(id TEXT PRIMARY KEY,station_id TEXT NOT NULL REFERENCES channels(id),state TEXT NOT NULL);
CREATE TABLE frame_current(station_id TEXT NOT NULL REFERENCES channels(id),frame_id TEXT NOT NULL REFERENCES stories(id),target_id TEXT NOT NULL REFERENCES frame_targets(id),PRIMARY KEY(station_id,frame_id));
CREATE TABLE frame_targets(id TEXT PRIMARY KEY,station_id TEXT NOT NULL REFERENCES channels(id),frame_id TEXT NOT NULL REFERENCES stories(id),sequence INTEGER NOT NULL,data TEXT NOT NULL);
CREATE TABLE frame_variants(id TEXT PRIMARY KEY,target_id TEXT NOT NULL REFERENCES frame_targets(id),preparation_id TEXT NOT NULL UNIQUE,segment_id TEXT NOT NULL UNIQUE REFERENCES segments(id),data TEXT NOT NULL);
CREATE TABLE listener_activity(listener_id TEXT NOT NULL, session_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), day TEXT NOT NULL, listened_ms INTEGER NOT NULL CHECK(listened_ms>0), PRIMARY KEY(listener_id,session_id,segment_id,day), FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id));
CREATE TABLE listener_completion_facts(
listener_id TEXT NOT NULL, completion_id TEXT NOT NULL, station_id TEXT NOT NULL,
publication_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id),
coverage_id TEXT NOT NULL, completed_at TEXT NOT NULL, account_id TEXT REFERENCES accounts(id),
test_traffic INTEGER NOT NULL CHECK(test_traffic IN (0,1)), data TEXT NOT NULL,
PRIMARY KEY(listener_id,completion_id));
CREATE TABLE listener_history(listener_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), completed_at TEXT NOT NULL, PRIMARY KEY(listener_id,segment_id));
CREATE TABLE listener_preferences(listener_id TEXT PRIMARY KEY, version INTEGER NOT NULL, favorite_stations TEXT NOT NULL, playback_rate REAL NOT NULL, volume REAL NOT NULL, transition_style TEXT NOT NULL DEFAULT 'cue');
CREATE TABLE listener_segment_time(listener_id TEXT NOT NULL, session_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), listened_ms INTEGER NOT NULL CHECK(listened_ms>=0), PRIMARY KEY(listener_id,session_id,segment_id), FOREIGN KEY(listener_id,session_id) REFERENCES listener_sessions(listener_id,session_id));
CREATE TABLE listener_sessions(listener_id TEXT NOT NULL, session_id TEXT NOT NULL, station_id TEXT REFERENCES channels(id), started_at TEXT NOT NULL, updated_at TEXT NOT NULL, listened_ms INTEGER NOT NULL CHECK(listened_ms>=0), ended INTEGER NOT NULL, account_id TEXT REFERENCES accounts(id), test_traffic INTEGER NOT NULL DEFAULT 0 CHECK(test_traffic IN (0,1)), PRIMARY KEY(listener_id,session_id));
CREATE TABLE listener_tracking(id INTEGER PRIMARY KEY CHECK(id=1), started_at TEXT NOT NULL);
INSERT INTO "listener_tracking" VALUES(1,'2026-10-12T00:00:00.000000000Z');
CREATE TABLE onboarding_progress(
listener_id TEXT NOT NULL, flow TEXT NOT NULL CHECK(flow IN ('listening','creation')),
account_id TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL CHECK(revision>=1),
status TEXT NOT NULL CHECK(status IN ('in_progress','dismissed','completed')),
started_at TEXT, dismissed_at TEXT, completed_at TEXT, updated_at TEXT NOT NULL,
started_test_traffic INTEGER CHECK(started_test_traffic IN (0,1)),
completed_test_traffic INTEGER CHECK(completed_test_traffic IN (0,1)),
data TEXT NOT NULL, PRIMARY KEY(listener_id,flow));
CREATE TABLE pipeline_checkpoints(channel_id TEXT PRIMARY KEY, change_id INTEGER NOT NULL);
CREATE TABLE pipeline_events(id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, kind TEXT NOT NULL, story_id TEXT NOT NULL, source_id TEXT NOT NULL, fetch_id INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE production_policy(id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER NOT NULL,data TEXT NOT NULL);
INSERT INTO "production_policy" VALUES(1,1,'{"version":1,"stopped":true,"limits":null}');
CREATE TABLE report_topics(report_id TEXT NOT NULL REFERENCES articles(id), source_id TEXT NOT NULL REFERENCES sources(id), topic_id TEXT NOT NULL REFERENCES topics(id), PRIMARY KEY(report_id,source_id,topic_id));
CREATE TABLE report_versions(report_id TEXT NOT NULL REFERENCES articles(id), version INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(report_id,version));
CREATE TABLE reviewed_segments(cache_key TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE segments(id TEXT PRIMARY KEY, story_id TEXT NOT NULL REFERENCES stories(id), story_version INTEGER NOT NULL, cache_key TEXT UNIQUE NOT NULL, data TEXT NOT NULL);
CREATE TABLE show_segments(show_id TEXT NOT NULL REFERENCES shows(id), position INTEGER NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id), PRIMARY KEY(show_id,position));
CREATE TABLE shows(id TEXT PRIMARY KEY, channel_id TEXT NOT NULL, created_at TEXT NOT NULL, data TEXT NOT NULL);
CREATE TABLE source_reports(source_id TEXT NOT NULL REFERENCES sources(id), report_id TEXT NOT NULL REFERENCES articles(id), PRIMARY KEY(source_id,report_id));
CREATE TABLE sources(id TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE station_programming(
station_id TEXT PRIMARY KEY REFERENCES channels(id), revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL);
CREATE TABLE station_programming_operations(
station_id TEXT NOT NULL REFERENCES channels(id), request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(station_id,request_id));
CREATE TABLE station_publications(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
segment_id TEXT NOT NULL UNIQUE REFERENCES segments(id), story_id TEXT NOT NULL REFERENCES stories(id),
data TEXT NOT NULL, superseded_at TEXT, withdrawn_at TEXT);
CREATE TABLE station_segment_coverage(
station_id TEXT NOT NULL, segment_id TEXT NOT NULL REFERENCES segments(id),
publication_id TEXT NOT NULL UNIQUE, associated_at TEXT NOT NULL, data TEXT NOT NULL,
PRIMARY KEY(station_id,segment_id));
CREATE TABLE station_setup_suggestions(id TEXT PRIMARY KEY,station_id TEXT NOT NULL REFERENCES channels(id),request_id TEXT NOT NULL,payload_hash TEXT NOT NULL,data TEXT NOT NULL,input_data TEXT NOT NULL,UNIQUE(station_id,request_id));
CREATE TABLE stories(id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE story_reports(report_id TEXT PRIMARY KEY REFERENCES articles(id), story_id TEXT NOT NULL REFERENCES stories(id));
CREATE TABLE story_topics(story_id TEXT NOT NULL REFERENCES stories(id), topic_id TEXT NOT NULL REFERENCES topics(id), PRIMARY KEY(story_id,topic_id));
CREATE TABLE story_versions(story_id TEXT NOT NULL REFERENCES stories(id), version INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(story_id,version));
CREATE TABLE system_settings(
key TEXT PRIMARY KEY CHECK(key IN ('production_models','advertising')),
revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL, updated_at TEXT NOT NULL);
INSERT INTO "system_settings" VALUES('advertising',1,'{"enabled":false,"basis":"unconfigured","tiers":{"free":{"ad_free":false,"interval":null},"creator":{"ad_free":false,"interval":null},"studio":{"ad_free":true,"interval":null}},"house_creative_id":null}','2026-10-12T23:10:09.834098742Z');
CREATE TABLE system_settings_revisions(
key TEXT NOT NULL REFERENCES system_settings(key), revision INTEGER NOT NULL CHECK(revision>=2),
data TEXT NOT NULL, actor_id TEXT NOT NULL, action TEXT NOT NULL, at TEXT NOT NULL, result TEXT NOT NULL,
PRIMARY KEY(key,revision));
CREATE TABLE topic_sources(topic_id TEXT NOT NULL REFERENCES topics(id), source_id TEXT NOT NULL REFERENCES sources(id), version INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY(topic_id,source_id));
CREATE TABLE topics(id TEXT PRIMARY KEY, version INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE transition_audio(key TEXT PRIMARY KEY REFERENCES transition_lines(key), audio_key TEXT NOT NULL, rejected INTEGER NOT NULL);
CREATE TABLE transition_lines(key TEXT PRIMARY KEY, channel_id TEXT NOT NULL REFERENCES channels(id), from_segment_id TEXT NOT NULL REFERENCES segments(id), to_segment_id TEXT NOT NULL REFERENCES segments(id), data TEXT NOT NULL);
CREATE TABLE usage_events(id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, station_id TEXT NOT NULL, data TEXT NOT NULL, admitted INTEGER NOT NULL DEFAULT 0, payer_id TEXT NOT NULL DEFAULT '', settled INTEGER NOT NULL DEFAULT 1, charged_microusd INTEGER);
CREATE TABLE usage_settings(id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL, data TEXT NOT NULL);
INSERT INTO "usage_settings" VALUES(1,1,'{"version":1,"tracking_started_at":"2026-10-12T23:10:09.839176823Z","rates":[]}');
CREATE INDEX usage_event_date ON usage_events(at,station_id);
CREATE UNIQUE INDEX topic_name ON topics(lower(json_extract(data,'$.name')));
CREATE INDEX pipeline_story ON pipeline_events(story_id,id);
CREATE INDEX pipeline_source ON pipeline_events(source_id,id);
CREATE UNIQUE INDEX source_owner_name ON sources(coalesce(json_extract(data,'$.owner_id'),''),lower(json_extract(data,'$.name')));
CREATE UNIQUE INDEX account_handle ON accounts(lower(handle));
CREATE INDEX session_account ON account_sessions(account_id);
CREATE UNIQUE INDEX account_email ON accounts(email) WHERE email<>'';
CREATE INDEX invitation_account ON account_invitations(account_id);
CREATE INDEX reset_account ON account_password_resets(account_id);
CREATE INDEX account_action_target ON account_actions(account_id,id);
CREATE INDEX creator_token_station ON creator_station_tokens(station_id,created_at);
CREATE INDEX usage_admission_period ON usage_events(admitted,at,payer_id);
CREATE INDEX creator_draft_owner ON creator_drafts(station_id,owner_id);
CREATE UNIQUE INDEX station_publication_current
ON station_publications(station_id,story_id) WHERE superseded_at IS NULL;
CREATE INDEX creator_story_document_owner ON creator_story_documents(owner_id,origin_station_id);
CREATE UNIQUE INDEX creator_draft_external_identity
ON creator_drafts(station_id,json_extract(data,'$.external_id'))
WHERE coalesce(json_extract(data,'$.external_id'),'')<>'';
CREATE INDEX creator_generation_station ON creator_draft_generations(station_id);
CREATE INDEX completion_station_coverage ON listener_completion_facts(listener_id,station_id,coverage_id);
CREATE INDEX completion_station_date ON listener_completion_facts(station_id,completed_at);
CREATE INDEX agent_work_development ON agent_report_events(station_id,work_item_id,development_id);
CREATE INDEX feedback_status_date ON feedback_reports(status,created_at);
CREATE UNIQUE INDEX onboarding_account_flow ON onboarding_progress(account_id,flow) WHERE account_id<>'';
CREATE INDEX onboarding_start ON onboarding_progress(flow,started_at);
CREATE INDEX onboarding_completion ON onboarding_progress(flow,completed_at);
CREATE INDEX listener_activity_date ON listener_activity(listener_id,day);
CREATE INDEX listener_segment_history ON listener_segment_time(listener_id,segment_id);
DELETE FROM "sqlite_sequence";
COMMIT;
