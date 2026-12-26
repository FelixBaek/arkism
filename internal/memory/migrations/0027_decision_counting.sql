-- One decision row can stand for several: clearing a space writes one row that carries the number of memories
-- it removed, where it used to write one row for each. A row without a number still counts as one.
-- The day this migration was applied (schema_migrations.applied_at, found by its name) is also the day from
-- which the counts hold every change to a saved memory; DecisionsDetailedSince reads it. Only the function is
-- replaced: no table is read, locked or rewritten.
CREATE OR REPLACE FUNCTION arkism.count_decision() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE n bigint := CASE WHEN NEW.doc->'audit'->>'count' ~ '^[1-9][0-9]{0,11}$' THEN (NEW.doc->'audit'->>'count')::bigint ELSE 1 END;
BEGIN
 INSERT INTO arkism.decision_daily_counts AS c(workspace_id,project_id,day,kind,reason_code,count)
 VALUES(NEW.workspace_id,NEW.project_id,(COALESCE(NEW.updated_at,statement_timestamp()) AT TIME ZONE 'UTC')::date,
  NEW.kind,left(COALESCE(NEW.doc->'audit'->>'reason_code',''),64),n)
 ON CONFLICT (workspace_id,project_id,day,kind,reason_code) DO UPDATE SET count=c.count+n;
 RETURN NULL;
END $$;
