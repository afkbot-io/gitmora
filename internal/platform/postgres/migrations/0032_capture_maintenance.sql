-- TOAST stays transparent to canonical capture readers and does not rewrite existing rows.
DO $$
BEGIN
    ALTER TABLE capture_revisions ALTER COLUMN canonical SET COMPRESSION lz4;
EXCEPTION WHEN feature_not_supported THEN
    RAISE NOTICE 'PostgreSQL was built without LZ4; retaining its default capture compression';
END
$$;

CREATE TABLE capture_retired_sessions (
    repository_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    session_id uuid NOT NULL,
    retired_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (repository_id, session_id)
);

CREATE INDEX retrieval_jobs_capture_revision ON retrieval_jobs(repository_id,session_id,revision);
CREATE INDEX retrieval_jobs_project_pending ON retrieval_jobs(project_id,repository_id)
    WHERE completed_at IS NULL OR projection_version<2;
CREATE INDEX outbox_capture_session ON outbox_events(repository_id,(payload->>'session_id'))
    WHERE event_type='capture.revision_recorded';
