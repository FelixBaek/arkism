-- Anyone may register an OAuth client, so a full table must not stop the next connection. At the limit
-- the oldest clients nobody approved make room; a client with a grant, or with an approval code that can
-- still be redeemed, stays. Only when every client is approved does the registration fail (AKO03).
CREATE OR REPLACE FUNCTION arkism.oauth_register_client(id text, name text, uris text[], max_clients integer) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE excess bigint;
BEGIN
 DELETE FROM arkism.oauth_codes WHERE expires_at < statement_timestamp()-interval '1 day';
 DELETE FROM arkism.oauth_clients c WHERE c.created_at < statement_timestamp()-interval '1 day'
  AND NOT EXISTS (SELECT 1 FROM arkism.oauth_grants g WHERE g.client_id=c.client_id);
 SELECT count(*)-max_clients+1 INTO excess FROM arkism.oauth_clients;
 IF excess > 0 THEN
  DELETE FROM arkism.oauth_clients WHERE client_id IN (
   SELECT c.client_id FROM arkism.oauth_clients c
   WHERE NOT EXISTS (SELECT 1 FROM arkism.oauth_grants g WHERE g.client_id=c.client_id)
    AND NOT EXISTS (SELECT 1 FROM arkism.oauth_codes k WHERE k.client_id=c.client_id AND k.used_at IS NULL AND k.expires_at>statement_timestamp())
   ORDER BY c.created_at,c.client_id LIMIT excess);
  IF (SELECT count(*) FROM arkism.oauth_clients) >= max_clients THEN
   RAISE EXCEPTION 'oauth client limit' USING ERRCODE='AKO03';
  END IF;
 END IF;
 INSERT INTO arkism.oauth_clients(client_id,client_name,redirect_uris) VALUES(id,name,uris);
END $$;
