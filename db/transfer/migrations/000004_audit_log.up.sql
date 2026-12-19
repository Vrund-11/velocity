BEGIN;

CREATE TABLE audit_log (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id   UUID NOT NULL,
    action     TEXT NOT NULL,
    target_id  UUID NOT NULL,
    metadata   JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_transfer_audit_log_target ON audit_log (target_id, created_at DESC);

CREATE OR REPLACE FUNCTION prevent_transfer_audit_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_transfer_audit_log_immutable
    BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW
    EXECUTE FUNCTION prevent_transfer_audit_mutation();

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'transfer_app') THEN
        REVOKE UPDATE, DELETE ON audit_log FROM transfer_app;
    END IF;
END $$;

COMMIT;
