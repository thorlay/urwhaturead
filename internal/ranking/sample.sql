-- Freeze the latest representative of each event, then rank the entire daily pool.
WITH raw AS (
 SELECT a.id, a.created_at, a.source_id, coalesce(s.tags[1],'general') topic,
 coalesce('c:'||a.cluster_id::text, 'l:'||nullif(a.canonical_link,''), 't:'||nullif(a.normalized_title,''),'a:'||a.id::text) event_key,
 greatest(0,coalesce(a.reply_count,0)) replies
 FROM articles a JOIN sources s ON s.id=a.source_id
 WHERE a.created_at>=? AND a.created_at<? AND s.enabled AND NOT s.hidden_in_sidebar AND s.kind<>'thread'
), events AS (
 SELECT event_key,(array_agg(id ORDER BY created_at DESC,id DESC))[1] article_id,
 max(created_at) received_at, count(distinct source_id) source_count,max(replies) replies
 FROM raw GROUP BY event_key
), pool AS (
 SELECT e.*, r.topic,to_char(e.received_at AT TIME ZONE ?, 'YYYY-MM-DD') AS day,
 md5(? || e.event_key) lottery
 FROM events e JOIN raw r ON r.id=e.article_id
), ranked AS (
 SELECT *,row_number() OVER(PARTITION BY day ORDER BY received_at DESC,article_id DESC) recent,
 row_number() OVER(PARTITION BY day ORDER BY source_count DESC,replies DESC,received_at DESC,article_id DESC) popular
 FROM pool
), extras AS (
 SELECT *,row_number() OVER(PARTITION BY day,topic ORDER BY lottery) turn
 FROM ranked WHERE recent>10 AND popular>10
), chosen AS (
 SELECT *,0 AS turn FROM ranked WHERE recent<=10 OR popular<=10
 UNION ALL SELECT * FROM extras
), limited AS (
 SELECT *,row_number() OVER(PARTITION BY day ORDER BY turn,lottery) slot FROM chosen
), sample AS (
 SELECT *,row_number() OVER(PARTITION BY day ORDER BY md5('blind'||lottery)) position
 FROM limited WHERE slot<=40
)
SELECT b.*,a.title,a.link,s.name AS source,substring(textsend(coalesce(nullif(a.summary,''),a.content,'')) from 1 for 12000) AS excerpt
FROM sample b JOIN articles a ON a.id=b.article_id JOIN sources s ON s.id=a.source_id
ORDER BY day DESC,position
