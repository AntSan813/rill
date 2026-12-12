SELECT substr(json_extract(data,'$.at'),1,10) AS day,
       json_extract(data,'$.prompt_version') AS prompt,
       json_extract(data,'$.provider') AS provider,
       json_extract(data,'$.status') AS status,
       coalesce(json_extract(data,'$.failure'),'') AS failure,
       count(*) AS decisions,
       sum(json_extract(data,'$.confidence')>=0.5) AS p_ge_05,
       sum(json_extract(data,'$.confidence')>=0.7) AS p_ge_07,
       sum(json_extract(data,'$.new_facts')=1) AS new_facts_true
FROM story_match_decisions
WHERE json_extract(data,'$.at')>='2026-10-15'
GROUP BY 1,2,3,4,5 ORDER BY 1,2,3,4,5
