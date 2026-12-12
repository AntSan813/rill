-- One start/completion per listener, station and recording, in the ISO week of
-- its first measured audible day (or skip when no audible time was measured).
-- All measured minutes and session skip events belong to that start cohort;
-- replays add minutes/skips, not starts. Rates/shares are fractions, not percents.
-- History supplies completions; exact facts establish station/test provenance.
-- Legacy history is assigned only when exactly one observed station existed by
-- completion time. Ambiguous/untracked history stays unassigned, not estimated.
-- segments/segment_share count distinct exposed recordings, not listener starts.
WITH eligible_sessions AS (
  SELECT listener_id, session_id, station_id, started_at
  FROM listener_sessions
  WHERE test_traffic=0
), observations AS (
  SELECT a.listener_id, s.station_id, a.segment_id,
         max(julianday(a.day),julianday(s.started_at)) AS started_at,
         a.listened_ms, 0 AS early_skip, 0 AS later_skip
  FROM listener_activity a
  JOIN eligible_sessions s USING(listener_id,session_id)
  UNION ALL
  SELECT k.listener_id, s.station_id, k.segment_id,
         julianday(k.skipped_at), 0,
         k.position_ms<15000, k.position_ms>=15000
  FROM listener_segment_skips k
  JOIN eligible_sessions s USING(listener_id,session_id)
), cohorts AS (
  SELECT listener_id, station_id, segment_id, min(started_at) AS started_at,
         sum(listened_ms) AS listened_ms,
         sum(early_skip) AS early_skips, sum(later_skip) AS later_skips
  FROM observations
  GROUP BY listener_id,station_id,segment_id
), outcomes AS (
  SELECT c.*,
         coalesce(nullif(trim(json_extract(seg.data,'$.format')),''),'unknown') AS format,
         date(c.started_at,'-3 days','weekday 4') AS iso_thursday,
         EXISTS(
           SELECT 1 FROM listener_history h
           WHERE h.listener_id=c.listener_id AND h.segment_id=c.segment_id
             AND (
               EXISTS(
                 SELECT 1 FROM listener_completion_facts f
                 WHERE f.listener_id=h.listener_id AND f.segment_id=h.segment_id
                   AND f.station_id IS c.station_id AND f.test_traffic=0
                   AND julianday(f.completed_at)>=c.started_at
               )
               OR (
                 NOT EXISTS(
                   SELECT 1 FROM listener_completion_facts f
                   WHERE f.listener_id=h.listener_id AND f.segment_id=h.segment_id
                 )
                 AND julianday(h.completed_at)>=c.started_at
                 AND (
                   SELECT count(*) FROM cohorts observed
                   WHERE observed.listener_id=c.listener_id
                     AND observed.segment_id=c.segment_id
                     AND observed.started_at<=julianday(h.completed_at)
                 )=1
               )
             )
         ) AS completed
  FROM cohorts c
  JOIN segments seg ON seg.id=c.segment_id
), weekly AS (
  SELECT station_id, format,
         printf('%s-W%02d',strftime('%Y',iso_thursday),
                (cast(strftime('%j',iso_thursday) AS INTEGER)-1)/7+1) AS iso_week,
         count(*) AS started, sum(completed) AS completed,
         sum(early_skips) AS early_skips, sum(later_skips) AS later_skips,
         sum(listened_ms) AS listened_ms, count(DISTINCT segment_id) AS segments
  FROM outcomes
  GROUP BY station_id,format,iso_week
)
SELECT w.station_id,
       coalesce(json_extract(station.data,'$.name'),'Library / unknown') AS station_name,
       w.format, w.iso_week, w.started, w.completed,
       round(1.0*w.completed/w.started,4) AS completion_rate,
       w.early_skips, w.later_skips,
       round(w.listened_ms/60000.0,2) AS listened_minutes,
       w.segments,
       round(1.0*w.segments/sum(w.segments) OVER (PARTITION BY w.station_id,w.iso_week),4) AS segment_share
FROM weekly w
LEFT JOIN channels station ON station.id=w.station_id
ORDER BY w.station_id,w.iso_week,w.format;
