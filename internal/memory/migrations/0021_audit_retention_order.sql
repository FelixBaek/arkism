-- Audit retention deletes the oldest expired rows of one collection in batches.
-- Without this order every batch scanned and sorted the whole collection, so a
-- large backlog took hours. The literal collections match retentionBatchSQL.
CREATE INDEX memory_records_retention_order
ON arkism.memory_records (collection,updated_at)
WHERE collection IN ('audit_events','llm_requests');

-- The classifier guard acts only for the principal arkism.token_hash names;
-- without one, current_principal() finds nobody and the guard returns at once.
-- Testing the setting before the call keeps token-less maintenance deletes
-- (audit retention) from paying a principal lookup per row, which was most of
-- each batch's time. Calls that carry a token still run the guard unchanged.
DROP TRIGGER memory_records_classifier_guard ON arkism.memory_records;
CREATE TRIGGER memory_records_classifier_guard BEFORE INSERT OR UPDATE OR DELETE ON arkism.memory_records
FOR EACH ROW WHEN (COALESCE(current_setting('arkism.token_hash', true), '') <> '')
EXECUTE FUNCTION arkism.classifier_write_guard();
