BEGIN;

CREATE TABLE job_runs (
    job           TEXT NOT NULL,
    slot          TIMESTAMPTZ NOT NULL,
    status        TEXT NOT NULL CHECK (status IN ('running', 'completed', 'failed')),
    discrepancies INT NOT NULL DEFAULT 0,
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at   TIMESTAMPTZ,
    PRIMARY KEY (job, slot)
);

COMMIT;
