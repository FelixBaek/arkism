-- Saved-from labels (saved_from.go): new memory candidates, memories and sources record where they
-- were saved from. Memories and candidates written before carry no label; Init fills them in bounded,
-- resumable batches (saved_from_backfill.go), from what each record already holds, and changes no
-- text, revision or status. A record it can name nothing for gets an empty list, so it is read once.
-- This index finds the records still waiting without scanning every memory.
CREATE INDEX memory_records_saved_from_pending ON arkism.memory_records (collection,id)
WHERE collection IN ('memories','memory_candidates') AND NOT (doc ? 'saved_from');
