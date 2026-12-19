-- Least-privilege owner vs app roles across all 5 service databases.
-- Safe and idempotent to execute on both fresh initdb and existing Postgres instances.

DO $$
DECLARE
    svc TEXT;
    owner_role TEXT;
    app_role TEXT;
BEGIN
    FOREACH svc IN ARRAY ARRAY['wallet', 'auth', 'transfer', 'notification', 'webhook'] LOOP
        owner_role := svc || '_owner';
        app_role := svc || '_app';

        IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = owner_role) THEN
            EXECUTE format('CREATE ROLE %I WITH LOGIN PASSWORD %L', owner_role, 'payments');
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = app_role) THEN
            EXECUTE format('CREATE ROLE %I WITH LOGIN PASSWORD %L', app_role, 'payments');
        END IF;

        EXECUTE format('GRANT ALL PRIVILEGES ON DATABASE %I TO %I', svc, owner_role);
        EXECUTE format('GRANT CONNECT ON DATABASE %I TO %I', svc, app_role);
    END LOOP;
END $$;

\connect wallet
GRANT ALL ON SCHEMA public TO wallet_owner;
ALTER DEFAULT PRIVILEGES FOR ROLE wallet_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO wallet_app;
ALTER DEFAULT PRIVILEGES FOR ROLE wallet_owner IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO wallet_app;
GRANT USAGE ON SCHEMA public TO wallet_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO wallet_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO wallet_app;
DO $$ BEGIN
    IF to_regclass('public.transactions') IS NOT NULL THEN REVOKE UPDATE, DELETE ON transactions FROM wallet_app; END IF;
    IF to_regclass('public.entries') IS NOT NULL THEN REVOKE UPDATE, DELETE ON entries FROM wallet_app; END IF;
    IF to_regclass('public.audit_log') IS NOT NULL THEN REVOKE UPDATE, DELETE ON audit_log FROM wallet_app; END IF;
END $$;

\connect auth
GRANT ALL ON SCHEMA public TO auth_owner;
ALTER DEFAULT PRIVILEGES FOR ROLE auth_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO auth_app;
ALTER DEFAULT PRIVILEGES FOR ROLE auth_owner IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO auth_app;
GRANT USAGE ON SCHEMA public TO auth_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO auth_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO auth_app;

\connect transfer
GRANT ALL ON SCHEMA public TO transfer_owner;
ALTER DEFAULT PRIVILEGES FOR ROLE transfer_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO transfer_app;
ALTER DEFAULT PRIVILEGES FOR ROLE transfer_owner IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO transfer_app;
GRANT USAGE ON SCHEMA public TO transfer_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO transfer_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO transfer_app;
DO $$ BEGIN
    IF to_regclass('public.audit_log') IS NOT NULL THEN REVOKE UPDATE, DELETE ON audit_log FROM transfer_app; END IF;
END $$;

\connect notification
GRANT ALL ON SCHEMA public TO notification_owner;
ALTER DEFAULT PRIVILEGES FOR ROLE notification_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO notification_app;
ALTER DEFAULT PRIVILEGES FOR ROLE notification_owner IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO notification_app;
GRANT USAGE ON SCHEMA public TO notification_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO notification_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO notification_app;

\connect webhook
GRANT ALL ON SCHEMA public TO webhook_owner;
ALTER DEFAULT PRIVILEGES FOR ROLE webhook_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO webhook_app;
ALTER DEFAULT PRIVILEGES FOR ROLE webhook_owner IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO webhook_app;
GRANT USAGE ON SCHEMA public TO webhook_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO webhook_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO webhook_app;
