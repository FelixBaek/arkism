-- The bytes of a kept file are stored once and counted: the blob row says how many attachments use
-- them, and every read, attach, detach and clean-up checks that number against the attachments. Since
-- user scope isolation (0020) a person sees their own attachments only, so as soon as two people kept
-- the same file, or an administrator copied a space with other people's files in it, the numbers
-- differed and the file could be neither opened nor kept. The count now sees every attachment. It tells
-- a caller no more than the blob row does, which the same right (storage:internal) opens.
CREATE OR REPLACE FUNCTION arkism.blob_references(blob_digest text) RETURNS bigint
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 IF NOT (arkism.has_any_permission('storage:internal') OR EXISTS (SELECT 1 FROM pg_catalog.pg_roles
   WHERE rolname=COALESCE(NULLIF(current_setting('role',true),'none'),session_user::text)
   AND (rolsuper OR rolbypassrls OR rolname='arkism_init'))) THEN
  RAISE EXCEPTION 'blob count permission denied' USING ERRCODE='42501';
 END IF;
 RETURN (SELECT count(*) FROM arkism.memory_records WHERE collection='artifacts' AND doc->'artifact'->>'digest'=blob_digest);
END $$;

REVOKE ALL ON FUNCTION arkism.blob_references(text) FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('GRANT EXECUTE ON FUNCTION arkism.blob_references(text) TO %I', role_name);
  END IF;
 END LOOP;
END $$;
