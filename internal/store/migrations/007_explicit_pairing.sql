ALTER TABLE bindings ADD COLUMN pair_expires_at timestamptz;
ALTER TABLE bindings ADD COLUMN replaces_binding_id uuid REFERENCES bindings(id) ON DELETE SET NULL;

UPDATE bindings SET status='revoked', revoked_at=clock_timestamp(), access_revision=access_revision+1
WHERE approved_at IS NULL AND status IN ('pending','disabled');

DROP INDEX live_binding;
CREATE UNIQUE INDEX live_binding ON bindings(gateway_id,installation_id) WHERE status IN ('active','disabled');
CREATE UNIQUE INDEX pending_binding ON bindings(gateway_id,installation_id) WHERE status='pending';
