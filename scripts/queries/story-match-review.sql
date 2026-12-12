SELECT substr(json_extract(d.data,'$.at'),1,16) AS decided_at,
       json_extract(d.data,'$.status') AS status,
       json_extract(d.data,'$.provider') AS provider,
       round(json_extract(d.data,'$.confidence'),2) AS p_best,
       json_extract(d.data,'$.attach_threshold') AS threshold,
       (SELECT json_extract(c.value,'$.relation') FROM json_each(d.data,'$.candidates') c WHERE json_extract(c.value,'$.story_id')=json_extract(d.data,'$.proposed_story_id')) AS relation,
       json_extract(d.data,'$.new_facts') AS new_facts,
       json_extract(a.data,'$.publisher') || ': ' || json_extract(a.data,'$.title') AS new_report,
       (SELECT json_extract(r.data,'$.publisher') || ': ' || json_extract(r.data,'$.title') FROM json_each(d.data,'$.candidates') c JOIN articles r ON r.id=json_extract(c.value,'$.report_id') WHERE json_extract(c.value,'$.story_id')=json_extract(d.data,'$.proposed_story_id')) AS candidate_report,
       json_extract(d.data,'$.reason') AS reason,
       d.article_id AS report_id,
       json_extract(d.data,'$.proposed_story_id') AS candidate_story_id
FROM story_match_decisions d JOIN articles a ON a.id=d.article_id
WHERE json_extract(d.data,'$.prompt_version')='story-matching-v2'
  AND json_extract(d.data,'$.at')>='2026-10-22'
  AND json_extract(d.data,'$.confidence')>=0.5
ORDER BY decided_at
