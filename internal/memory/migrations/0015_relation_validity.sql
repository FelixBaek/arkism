-- Knowledge graph relations gain a weight, a validity window, the memory they were read from and
-- how they came to be (knowledge_graph.go, dream_triples.go). Rows written before keep weight 1, no
-- window (valid from always, never ending) and an empty provenance, so they read exactly as before.
-- provenance 'human' is a person's assertion; 'auto' is one the dream applied from an approved memory
-- (dream_run names the run, so its undo removes the row). An auto row never replaces a human one.
-- Graph expansion and the recall entity lane follow only rows whose valid_until is unset or later
-- than now. Relations whose evidence memory changes are still removed by sync_memory_record_graph.
ALTER TABLE arkism.relations
 ADD COLUMN weight double precision NOT NULL DEFAULT 1 CHECK (weight > 0 AND weight <= 1),
 ADD COLUMN valid_from timestamptz,
 ADD COLUMN valid_until timestamptz,
 ADD COLUMN source_memory text CHECK (source_memory IS NULL OR char_length(source_memory) BETWEEN 1 AND 256),
 ADD COLUMN provenance text NOT NULL DEFAULT '' CHECK (provenance IN ('','human','auto')),
 ADD COLUMN dream_run text CHECK (dream_run IS NULL OR char_length(dream_run) BETWEEN 1 AND 256),
 ADD CONSTRAINT relations_valid_window CHECK (valid_from IS NULL OR valid_until IS NULL OR valid_until > valid_from),
 ADD CONSTRAINT relations_auto_run CHECK (provenance <> 'auto' OR (dream_run IS NOT NULL AND source_memory IS NOT NULL));

-- The relations one memory gave, for the dream's undo and for cleanup.
CREATE INDEX relations_source_memory ON arkism.relations (organization_id,project_id,user_id,agent_id,source_memory)
 WHERE source_memory IS NOT NULL;
