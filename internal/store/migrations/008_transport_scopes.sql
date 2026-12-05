-- Additive, independently versioned extension: old binaries reject unknown
-- schema_migrations rows at startup, so this marker lives in transport_schema_migrations.
CREATE TABLE IF NOT EXISTS transport_schema_migrations (
    version integer PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS transport_scopes (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    gateway_id uuid NOT NULL REFERENCES gateways(id) ON DELETE CASCADE,
    binding_id uuid REFERENCES bindings(id) ON DELETE CASCADE,
    web_session_id uuid REFERENCES sessions(id) ON DELETE CASCADE,
    service text NOT NULL CHECK (service IN ('bridge.mobile.v1','bridge.web.v1')),
    generation bigint NOT NULL CHECK (generation > 0),
    authority text NOT NULL,
    group_id text NOT NULL UNIQUE,
    encrypted_key bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((service = 'bridge.mobile.v1' AND binding_id IS NOT NULL AND web_session_id IS NULL)
        OR (service = 'bridge.web.v1' AND web_session_id IS NOT NULL AND binding_id IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS transport_binding_scope ON transport_scopes(binding_id) WHERE binding_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS transport_web_scope ON transport_scopes(gateway_id,web_session_id) WHERE web_session_id IS NOT NULL;
INSERT INTO transport_schema_migrations(version) VALUES(1) ON CONFLICT DO NOTHING;
ALTER TABLE transport_scopes ADD COLUMN IF NOT EXISTS probe_level smallint NOT NULL DEFAULT 0 CHECK (probe_level BETWEEN 0 AND 6);
ALTER TABLE transport_scopes ADD COLUMN IF NOT EXISTS probe_next_at timestamptz;
ALTER TABLE transport_scopes ADD COLUMN IF NOT EXISTS probe_expires_at timestamptz;
ALTER TABLE transport_scopes ADD COLUMN IF NOT EXISTS probe_phase smallint NOT NULL DEFAULT 0 CHECK (probe_phase BETWEEN 0 AND 2);
INSERT INTO transport_schema_migrations(version) VALUES(3) ON CONFLICT DO NOTHING;
