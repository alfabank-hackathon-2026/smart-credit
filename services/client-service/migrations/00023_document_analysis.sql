-- +goose Up
-- A bank reader must present the exact version included in a committed client event.
ALTER TABLE application_documents ADD COLUMN bank_transferred_sha256 text;
UPDATE application_documents d SET bank_transferred_sha256=d.sha256
FROM assistance_prepared_documents p
WHERE p.id=d.id AND p.application_id=d.application_id AND p.bank_transferred_at IS NOT NULL
    AND p.metadata->>'sha256'=d.sha256;
-- The service decodes historical and rolling-upgrade writers' protobuf snapshots.
CREATE TABLE document_transmission_backfill (
    event_id uuid PRIMARY KEY REFERENCES outbox(event_id) ON DELETE CASCADE,
    invalid boolean NOT NULL DEFAULT false
);
COMMENT ON TABLE document_transmission_backfill IS 'Outbox events awaiting verification of the document versions sent to the bank.';
-- +goose StatementBegin
CREATE FUNCTION queue_document_transmission() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO document_transmission_backfill(event_id) VALUES (NEW.event_id);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER queue_document_transmission AFTER INSERT ON outbox
FOR EACH ROW WHEN (NEW.event_type IN ('ApplicationSubmitted','InfoProvided'))
EXECUTE FUNCTION queue_document_transmission();
INSERT INTO document_transmission_backfill(event_id) SELECT event_id FROM outbox
WHERE event_type IN ('ApplicationSubmitted','InfoProvided');

CREATE SEQUENCE document_analysis_revisions;
CREATE TABLE document_analysis_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    document_id uuid NOT NULL,
    application_document_id uuid REFERENCES application_documents(id) ON DELETE CASCADE,
    prepared_document_id uuid REFERENCES assistance_prepared_documents(id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES companies(org_id),
    sha256 text NOT NULL,
    profile_version text NOT NULL,
    company_inn text NOT NULL,
    document_type text NOT NULL,
    content_type text NOT NULL,
    period_from text NOT NULL,
    period_to text NOT NULL,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','processing','ready','partial','needs_review','failed','cancelled')),
    revision bigint NOT NULL DEFAULT nextval('document_analysis_revisions'),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    available_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    completed_at timestamptz,
    error_code text,
    report jsonb,
    CHECK (num_nonnulls(application_document_id,prepared_document_id)=1),
    CHECK (document_id=COALESCE(application_document_id,prepared_document_id)),
    CHECK ((state='processing')=(lease_until IS NOT NULL)),
    CHECK ((state IN ('ready','partial','needs_review'))=(report IS NOT NULL)),
    UNIQUE (document_id,sha256,profile_version,org_id,company_inn,document_type,content_type,period_from,period_to)
);
COMMENT ON TABLE document_analysis_jobs IS 'Processing state and results for a document version, analysis profile and company context.';
CREATE INDEX document_analysis_application_document ON document_analysis_jobs(application_document_id) WHERE application_document_id IS NOT NULL;
CREATE INDEX document_analysis_prepared_document ON document_analysis_jobs(prepared_document_id) WHERE prepared_document_id IS NOT NULL;
CREATE INDEX document_analysis_queued ON document_analysis_jobs(profile_version,available_at,id) WHERE state='queued';
CREATE INDEX document_analysis_leased ON document_analysis_jobs(profile_version,lease_until,id) WHERE state='processing';

-- Both owners use the same immutable document ID when the client applies a prepared file.
-- A pre-application file must retain its own live grant and scope.
CREATE VIEW document_analysis_sources AS
SELECT d.id AS document_id, d.id AS application_document_id, NULL::uuid AS prepared_document_id,
       a.org_id, c.inn AS company_inn, d.sha256, d.document_type, d.content_type,
       COALESCE(to_char(d.coverage_from,'YYYY-MM-DD'),'') AS period_from,
       COALESCE(to_char(d.coverage_to,'YYYY-MM-DD'),'') AS period_to,
       d.storage_bucket, d.storage_key, d.size_bytes
FROM application_documents d JOIN applications a ON a.id=d.application_id JOIN companies c ON c.org_id=a.org_id
UNION ALL
SELECT d.id, NULL::uuid, d.id, a.org_id, c.inn, d.metadata->>'sha256',
       d.metadata->>'document_type', COALESCE(d.metadata->>'content_type','application/octet-stream'),
       COALESCE(d.metadata#>>'{coverage_period,from}',''), COALESCE(d.metadata#>>'{coverage_period,to}',''),
       d.storage_bucket, d.storage_key, (d.metadata->>'size_bytes')::bigint
FROM assistance_prepared_documents d
JOIN client_assistances a ON a.id=d.assistance_id AND a.closed_at IS NULL
JOIN client_assistance_grants g ON g.id=d.grant_id AND g.assistance_id=a.id AND g.org_id=a.org_id
     AND g.need_id=a.need_id AND g.application_id IS NOT DISTINCT FROM a.application_id AND g.revoked_at IS NULL
JOIN companies c ON c.org_id=a.org_id
WHERE d.applied_at IS NULL AND d.review_status IS DISTINCT FROM 'REJECTED' AND d.expires_at>now() AND d.application_id IS NOT DISTINCT FROM a.application_id
  AND (a.application_id IS NULL OR EXISTS (
      SELECT 1 FROM applications app WHERE app.id=a.application_id AND app.org_id=a.org_id
          AND app.status NOT IN ('CLOSED','REJECTED','DISBURSED') AND app.pending_action IS DISTINCT FROM 'CANCEL_PENDING'
  ));

CREATE VIEW current_document_analysis_jobs AS
SELECT j.*, s.storage_bucket,s.storage_key,s.size_bytes
FROM document_analysis_jobs j JOIN document_analysis_sources s
  USING (document_id,org_id,sha256,company_inn,document_type,content_type,period_from,period_to)
WHERE j.application_document_id IS NOT DISTINCT FROM s.application_document_id
  AND j.prepared_document_id IS NOT DISTINCT FROM s.prepared_document_id;

-- +goose Down
DROP VIEW current_document_analysis_jobs;
DROP VIEW document_analysis_sources;
DROP TABLE document_analysis_jobs;
DROP SEQUENCE document_analysis_revisions;
DROP TRIGGER queue_document_transmission ON outbox;
DROP FUNCTION queue_document_transmission();
DROP TABLE document_transmission_backfill;
ALTER TABLE application_documents DROP COLUMN bank_transferred_sha256;
