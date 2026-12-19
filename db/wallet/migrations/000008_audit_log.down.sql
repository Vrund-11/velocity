BEGIN;

DROP TRIGGER IF EXISTS trg_audit_log_immutable ON audit_log;
DROP TABLE IF EXISTS audit_log;

COMMIT;
