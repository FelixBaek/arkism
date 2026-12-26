package memory

import (
	"context"
	"time"
)

// savedFromBackfillBatch is how many records one backfill statement labels.
const savedFromBackfillBatch = 500

// savedFromBackfillSQL labels up to $1 memories and candidates that have no saved_from yet, from what
// each already holds (migration 0022). It mirrors savedFromFor, savedFromChannel and savedFromAgent:
//   - created by an API key (app:<id>) -> api_key with the key's name; over OAuth (oauth:<grant>) ->
//     connector with the client's name; by the PC capture service -> hook on the pc
//   - generator pipeline memory-mcp-v1 -> mcp; ark-command-v1 -> cli; <agent>-hook-v1 or -v2, -reflect-v1
//     and session-processor-v1 -> hook; <agent>-import-v1 -> import
//   - agent: the <agent> of such a pipeline, else the origin_product of the capture source the record
//     names (source_event_id), spellings folded as savedFromAgent
//   - a person's own write (created_by_type human, no generator) -> app
//
// A record none of these name gets an empty list in doc only: unknown stays empty rather than guessed,
// the row is not read again, and its record (payload) is left exactly as it was. A labelled row gets the
// field in both payload and doc, which hold the same document (storageDoc).
const savedFromBackfillSQL = `WITH base AS (
 SELECT r.collection, r.id,
  COALESCE(r.doc->>'created_by','') AS created_by,
  COALESCE(r.doc->>'created_by_type','') AS created_by_type,
  COALESCE(r.doc->'generator'->>'pipeline_version','') AS pipe,
  lower(COALESCE((SELECT s.doc->>'origin_product' FROM arkism.memory_records s WHERE s.collection='sources' AND s.id=r.doc->>'source_event_id'),'')) AS product
 FROM arkism.memory_records r
 WHERE r.collection IN ('memories','memory_candidates') AND NOT (r.doc ? 'saved_from')
 ORDER BY r.collection, r.id LIMIT $1
), shaped AS (
 SELECT collection, id, created_by,
  CASE
   WHEN created_by LIKE 'app:%' THEN 'api_key'
   WHEN created_by LIKE 'oauth:%' THEN 'connector'
   WHEN created_by='pc-capture' THEN 'hook'
   WHEN product='assistant_api' THEN 'api_key'
   WHEN product IN ('space_import','claude_memory') THEN 'import'
   WHEN product='arkism' THEN 'app'
   WHEN pipe='memory-mcp-v1' THEN 'mcp'
   WHEN pipe='ark-command-v1' THEN 'cli'
   WHEN pipe ~ '-(hook-v[12]|reflect-v1)$' OR pipe='session-processor-v1' THEN 'hook'
   WHEN pipe ~ '-import-v1$' THEN 'import'
   WHEN created_by_type='human' AND pipe='' THEN 'app'
   ELSE '' END AS channel,
  CASE
   WHEN created_by LIKE 'app:%' OR created_by LIKE 'oauth:%' THEN ''
   WHEN pipe ~ '^[a-z][a-z0-9-]*-(hook-v[12]|reflect-v1|import-v1)$' AND pipe<>'agent-memory-import-v1'
    THEN replace(regexp_replace(pipe,'-(hook-v[12]|reflect-v1|import-v1)$',''),'-','_')
   ELSE product END AS agent_raw,
  CASE WHEN created_by='pc-capture' THEN 'pc' ELSE '' END AS host
 FROM base
), named AS (
 SELECT collection, id, channel, host,
  CASE
   WHEN agent_raw IN ('','assistant_api','arkism','space_import','work_checkpoint','wiki','brain','langgraph','mcp_client')
    OR agent_raw LIKE 'synthetic-%' THEN ''
   WHEN agent_raw IN ('claude-code','claudecode','claude_memory') THEN 'claude_code'
   WHEN agent_raw IN ('antigravity','agy','gemini_cli','gemini-cli') THEN 'gemini'
   WHEN agent_raw IN ('meta_muse','meta-muse','metamuse') THEN 'muse'
   WHEN agent_raw IN ('open_code','open-code') THEN 'opencode'
   ELSE agent_raw END AS agent,
  CASE
   WHEN created_by LIKE 'app:%' THEN (SELECT k.name FROM arkism.api_keys k WHERE 'app:'||k.id=sh.created_by)
   WHEN created_by LIKE 'oauth:%' THEN (SELECT c.client_name FROM arkism.oauth_grants g JOIN arkism.oauth_clients c ON c.client_id=g.client_id WHERE 'oauth:'||g.id=sh.created_by)
  END AS app
 FROM shaped sh
), labels AS (
 SELECT collection, id, CASE WHEN agent<>'' OR channel<>'' THEN jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
   'agent', NULLIF(agent,''), 'channel', NULLIF(channel,''),
   'app', CASE WHEN char_length(trim(app)) BETWEEN 1 AND 80 THEN trim(app) END, 'host', NULLIF(host,''))))
  ELSE '[]'::jsonb END AS label
 FROM named
)
UPDATE arkism.memory_records r SET
 doc=jsonb_set(r.doc,'{saved_from}',b.label),
 payload=CASE WHEN b.label='[]'::jsonb THEN r.payload ELSE convert_to(jsonb_set(convert_from(r.payload,'UTF8')::jsonb,'{saved_from}',b.label)::text,'UTF8') END
FROM labels b
WHERE r.collection=b.collection AND r.id=b.id AND NOT (r.doc ? 'saved_from')`

// BackfillSavedFrom labels earlier memories and candidates within budget. It reports how many it
// labelled and whether some are still waiting; a later Init continues where this one stopped.
func (p *Postgres) BackfillSavedFrom(ctx context.Context, budget time.Duration) (int, bool, error) {
	deadline, filled := time.Now().Add(budget), 0
	for time.Now().Before(deadline) && ctx.Err() == nil {
		tag, err := p.q().Exec(ctx, savedFromBackfillSQL, savedFromBackfillBatch)
		if err != nil {
			return filled, true, pgErr(err)
		}
		filled += int(tag.RowsAffected())
		if tag.RowsAffected() == 0 {
			return filled, false, nil
		}
	}
	return filled, true, nil
}
