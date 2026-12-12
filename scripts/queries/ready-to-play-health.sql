-- Run with: scripts/rill-operator sql < scripts/queries/ready-to-play-health.sql
-- One read-only statement; days and all timestamps are UTC. Visits are registered
-- non-test station sessions, including zero-audio attempts; audible_visits is the
-- subset with measured audio. Listening hours use activity's measured UTC day.
-- Sessions do not retain segment order or selection snapshots. Only an audible
-- session with exactly one observed segment can identify its first story here.
-- An exact ready workflow/audio receipt dated before the start is positive
-- readiness evidence, not proof of instant playback or fresh/eligible selection.
-- Every other visit is unknown; script timestamps never imply audio readiness.
-- Preparation outcomes are current states, grouped by UTC admission day. Ahead
-- means the retained background flag: listener promotion clears that flag, so
-- this split cannot reconstruct the original initiator or ahead spend/waste.
-- Judge coverage projects CURRENT enabled source/topic selections, owner scope
-- and max-age onto the window ending at each UTC day-end. Arrival-only days and
-- the following day are included even without listening or production activity.
-- It includes matching
-- stories never prepared/judged. It is not historical eligibility: source/brief
-- edits, legacy imports, label fallback, frames and changed evidence are not
-- reconstructed. Any succeeded station/story judgment by day-end counts; this
-- does not assert the current evidence/brief/provider cache key is approved.
-- Manual, original-only and agent-source stations have unknown judge coverage.
-- Preparation and spend include operator/test work: those receipts do not carry
-- the listening session's test-traffic provenance. Spend is ledger charge/estimate,
-- including shared-stage charges
-- bearing a station ID; it is not an invoice. Unsettled reservations are counted
-- separately. Unknown costs stay NULL, and make total spend/hour unknown.
-- Wait percentiles use nearest rank. Between-story waits >0 count as stalls.
-- Their day is SERVER RECEIPT day, so delayed heartbeats shift attribution.
-- Wait timings/rates stay NULL until a station/day has wait observations (PR 2).
WITH RECURSIVE measurement AS (
  -- Mirrors the planned judge window; keep this reporting window adjustable here.
  SELECT 48.0 AS judge_window_hours,
         -- Matches the existing default station age window when curation is absent.
         336.0 AS default_max_age_hours
), selection_sizes AS (
  -- Scalar JSON avoids json_each's virtual-table initialization, which the
  -- operator's SELECT-only authorizer correctly refuses on some SQLite builds.
  SELECT id AS station_id,max(coalesce(json_array_length(data,'$.source_ids'),0),
                             coalesce(json_array_length(data,'$.topic_ids'),0)) AS size
  FROM channels
), selection_positions(station_id,position,size) AS (
  SELECT station_id,0,size FROM selection_sizes WHERE size>0
  UNION ALL
  SELECT station_id,position+1,size FROM selection_positions WHERE position+1<size
), sessions AS (
  SELECT * FROM listener_sessions
  WHERE test_traffic=0 AND station_id IS NOT NULL
), preparations AS (
  SELECT station_id, resource_id AS story_id, date(created_at) AS day, status,
         coalesce(json_extract(data,'$.background'),0)=1 AS ahead,
         json_extract(data,'$.code') AS code,
         json_extract(data,'$.result.segment_id') AS segment_id,
         json_extract(data,'$.result.audio_key') AS audio_key,
         julianday(json_extract(data,'$.updated_at')) AS updated_at
  FROM workflow_operations WHERE kind='station_preparation'
), ready_audio AS (
  SELECT station_id, segment_id, min(updated_at) AS ready_at
  FROM preparations
  WHERE status='ready' AND coalesce(segment_id,'')<>'' AND coalesce(audio_key,'')<>''
  GROUP BY station_id,segment_id
), session_segments AS (
  SELECT listener_id,session_id,count(*) AS segments,min(segment_id) AS segment_id
  FROM listener_segment_time GROUP BY listener_id,session_id
), visits AS (
  SELECT s.station_id,date(s.started_at) AS day,count(*) AS visits,
         sum(s.listened_ms>0) AS audible_visits,
         sum(s.listened_ms>0 AND observed.segments=1) AS single_story_visits,
         sum(CASE WHEN s.listened_ms>0 AND observed.segments=1
                        AND audio.ready_at<=julianday(s.started_at) THEN 1 ELSE 0 END)
           AS first_story_ready_by_start_visits
  FROM sessions s
  LEFT JOIN session_segments observed USING(listener_id,session_id)
  LEFT JOIN ready_audio audio ON audio.station_id=s.station_id AND audio.segment_id=observed.segment_id
  GROUP BY s.station_id,day
), listening AS (
  SELECT s.station_id,a.day,sum(a.listened_ms) AS listened_ms
  FROM listener_activity a JOIN sessions s USING(listener_id,session_id)
  GROUP BY s.station_id,a.day
), waits AS (
  SELECT s.station_id,date(w.waited_at) AS day,w.kind,w.wait_ms
  FROM listener_playback_waits w JOIN sessions s USING(listener_id,session_id)
), ranked_starts AS (
  SELECT station_id,day,wait_ms,
         row_number() OVER (PARTITION BY station_id,day ORDER BY wait_ms) AS rank,
         count(*) OVER (PARTITION BY station_id,day) AS samples
  FROM waits WHERE kind='start'
), first_audio AS (
  SELECT station_id,day,
         max(CASE WHEN rank=(samples+1)/2 THEN wait_ms END) AS first_audio_p50_ms,
         max(CASE WHEN rank=(9*samples+9)/10 THEN wait_ms END) AS first_audio_p90_ms
  FROM ranked_starts GROUP BY station_id,day
), wait_totals AS (
  SELECT station_id,day,sum(kind='start') AS start_wait_samples,
         sum(kind='between') AS between_wait_samples,
         sum(kind='between' AND wait_ms>0) AS stalls
  FROM waits GROUP BY station_id,day
), preparation_totals AS (
  SELECT station_id,day,
         sum(ahead) AS ahead_preparations,
         sum(ahead AND status='ready') AS ahead_ready,
         sum(ahead AND (status='rejected' OR status='failed' AND code IN
             ('editorial_review_rejected','review_rejected','dialogue_invalid'))) AS ahead_rejected,
         sum(ahead AND status IN ('failed','expired','interrupted','canceled','superseded')
             AND NOT (status='failed' AND coalesce(code,'') IN
             ('editorial_review_rejected','review_rejected','dialogue_invalid'))) AS ahead_failed,
         sum(ahead AND status IN ('pending','running','waiting')) AS ahead_open,
         sum(NOT ahead) AS listener_preparations,
         sum(NOT ahead AND status='ready') AS listener_ready,
         sum(NOT ahead AND (status='rejected' OR status='failed' AND code IN
             ('editorial_review_rejected','review_rejected','dialogue_invalid'))) AS listener_rejected,
         sum(NOT ahead AND status IN ('failed','expired','interrupted','canceled','superseded')
             AND NOT (status='failed' AND coalesce(code,'') IN
             ('editorial_review_rejected','review_rejected','dialogue_invalid'))) AS listener_failed,
         sum(NOT ahead AND status IN ('pending','running','waiting')) AS listener_open
  FROM preparations GROUP BY station_id,day
), usage_costs AS (
  SELECT station_id,date(at) AS day,settled,
         coalesce(charged_microusd/1000000.0,
                  json_extract(data,'$.admission.charged_microusd')/1000000.0,
                  json_extract(data,'$.estimated_usd')) AS usd
  FROM usage_events WHERE station_id<>''
), spend AS (
  SELECT station_id,day,count(*) AS provider_attempts,sum(usd) AS known_spend_usd,
         count(*)-count(usd) AS unknown_cost_attempts,sum(settled=0) AS unsettled_attempts
  FROM usage_costs GROUP BY station_id,day
), days AS (
  SELECT station_id,day FROM visits UNION SELECT station_id,day FROM listening
  UNION SELECT station_id,day FROM wait_totals
  UNION SELECT station_id,day FROM preparation_totals
  UNION SELECT station_id,day FROM spend
  UNION SELECT station_id,date(json_extract(data,'$.at')) FROM story_judgments
        WHERE state='succeeded' AND json_extract(data,'$.at') IS NOT NULL
  UNION SELECT station_id,date(first_seen) FROM source_stories
  UNION SELECT station_id,date(first_seen,'+1 day') FROM source_stories CROSS JOIN measurement
        WHERE judge_window_hours>24.0 AND date(first_seen,'+1 day')<=date('now')
), source_stories AS (
  SELECT c.id AS station_id,story.id AS story_id,
         julianday(json_extract(story.data,'$.first_seen')) AS first_seen,
         min(julianday(json_extract(story.data,'$.latest_published_at')),
             max(julianday(json_extract(a.data,'$.published_at')))) AS reporting_at
  FROM channels c JOIN sources source
    ON json_extract(source.data,'$.enabled')=1
   AND (coalesce(json_extract(source.data,'$.owner_id'),'')=''
        OR json_extract(source.data,'$.owner_id')=json_extract(c.data,'$.owner_id'))
   AND (coalesce(json_type(c.data,'$.source_ids'),'null')='null'
        OR EXISTS(SELECT 1 FROM selection_positions picked WHERE picked.station_id=c.id
          AND json_extract(c.data,'$.source_ids['||picked.position||']')=source.id))
  JOIN source_reports link ON link.source_id=source.id
  JOIN articles a ON a.id=link.report_id
  JOIN story_reports membership ON membership.report_id=a.id
  JOIN stories story ON story.id=membership.story_id
  WHERE coalesce(json_extract(story.data,'$.origin'),'') IN ('','reported')
    AND coalesce(json_extract(story.data,'$.merged_into_story_id'),'')=''
    AND (a.acquisition_scope='' OR a.acquisition_scope=json_extract(c.data,'$.owner_id'))
    AND a.acquisition_scope=coalesce(json_extract(story.data,'$.acquisition_scope'),'')
    AND (coalesce(json_array_length(c.data,'$.topic_ids'),0)=0 OR EXISTS(
      SELECT 1 FROM report_topics tagged JOIN topics topic ON topic.id=tagged.topic_id
      JOIN selection_positions picked ON picked.station_id=c.id
        AND json_extract(c.data,'$.topic_ids['||picked.position||']')=topic.id
      WHERE tagged.report_id=a.id AND tagged.source_id=source.id AND json_extract(topic.data,'$.enabled')=1))
  GROUP BY c.id,story.id
), judge_coverage AS (
  SELECT d.station_id,d.day,count(candidate.story_id) AS source_in_window_stories,
         sum(CASE WHEN EXISTS(SELECT 1 FROM story_judgments judgment
           WHERE judgment.station_id=d.station_id AND judgment.story_id=candidate.story_id
             AND judgment.state='succeeded'
             AND julianday(json_extract(judgment.data,'$.at'))<julianday(d.day,'+1 day'))
           THEN 1 ELSE 0 END) AS judged_source_in_window_stories
  FROM days d JOIN channels c ON c.id=d.station_id CROSS JOIN measurement m
  LEFT JOIN source_stories candidate ON candidate.station_id=d.station_id
   AND candidate.first_seen>=julianday(d.day,'+1 day')-m.judge_window_hours/24.0
   AND candidate.first_seen<julianday(d.day,'+1 day')
   AND candidate.reporting_at<julianday(d.day,'+1 day')
   AND candidate.reporting_at>=julianday(d.day,'+1 day')-
       coalesce(json_extract(c.data,'$.curation.max_age_hours'),m.default_max_age_hours)/24.0
  WHERE coalesce(json_extract(c.data,'$.publication_mode'),'')<>'manual'
    AND coalesce(json_extract(c.data,'$.source_mode'),'') NOT IN ('original_only','agent_session')
  GROUP BY d.station_id,d.day
)
SELECT d.station_id,json_extract(c.data,'$.name') AS station_name,d.day,
       coalesce(v.visits,0) AS visits,coalesce(v.audible_visits,0) AS audible_visits,
       coalesce(v.single_story_visits,0) AS single_story_visits,
       coalesce(v.first_story_ready_by_start_visits,0) AS first_story_ready_by_start_visits,
       coalesce(v.visits-v.first_story_ready_by_start_visits,0) AS first_story_readiness_unknown_visits,
       round(coalesce(l.listened_ms,0)/3600000.0,6) AS listened_hours,
       coalesce(w.start_wait_samples,0) AS start_wait_samples,
       a.first_audio_p50_ms,a.first_audio_p90_ms,
       coalesce(w.between_wait_samples,0) AS between_wait_samples,
       w.stalls,round(w.stalls*3600000.0/nullif(l.listened_ms,0),6) AS stalls_per_listened_hour,
       coalesce(p.ahead_preparations,0) AS ahead_preparations,coalesce(p.ahead_ready,0) AS ahead_ready,
       coalesce(p.ahead_rejected,0) AS ahead_rejected,coalesce(p.ahead_failed,0) AS ahead_failed,
       coalesce(p.ahead_open,0) AS ahead_open,
       coalesce(p.listener_preparations,0) AS listener_preparations,coalesce(p.listener_ready,0) AS listener_ready,
       coalesce(p.listener_rejected,0) AS listener_rejected,coalesce(p.listener_failed,0) AS listener_failed,
       coalesce(p.listener_open,0) AS listener_open,
       j.source_in_window_stories,j.judged_source_in_window_stories,
       round(1.0*j.judged_source_in_window_stories/nullif(j.source_in_window_stories,0),6) AS judge_coverage,
       coalesce(s.provider_attempts,0) AS provider_attempts,
       CASE WHEN s.provider_attempts IS NULL THEN 0 ELSE s.known_spend_usd END AS known_spend_usd,
       coalesce(s.unknown_cost_attempts,0) AS unknown_cost_attempts,
       coalesce(s.unsettled_attempts,0) AS unsettled_attempts,
       CASE WHEN coalesce(s.unknown_cost_attempts,0)=0 THEN
         round(coalesce(s.known_spend_usd,0)*3600000.0/nullif(l.listened_ms,0),6)
       END AS spend_per_listened_hour_usd
FROM days d
LEFT JOIN channels c ON c.id=d.station_id
LEFT JOIN visits v USING(station_id,day)
LEFT JOIN listening l USING(station_id,day)
LEFT JOIN wait_totals w USING(station_id,day)
LEFT JOIN first_audio a USING(station_id,day)
LEFT JOIN preparation_totals p USING(station_id,day)
LEFT JOIN judge_coverage j USING(station_id,day)
LEFT JOIN spend s USING(station_id,day)
ORDER BY d.station_id,d.day;
