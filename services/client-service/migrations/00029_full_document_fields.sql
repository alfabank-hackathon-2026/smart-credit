-- +goose Up
-- Old API instances can still upload or apply a prepared document during rollout.
-- Keep both queues independent so a v1 lease cannot publish a v2 report.
-- +goose StatementBegin
CREATE FUNCTION mirror_first_chunk_document_job() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO document_analysis_jobs (
        document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
        company_inn, document_type, content_type, period_from, period_to
    ) VALUES (
        NEW.document_id, NEW.application_document_id, NEW.prepared_document_id, NEW.org_id, NEW.sha256,
        'document-fields-qwen-v2', NEW.company_inn, NEW.document_type, NEW.content_type, NEW.period_from, NEW.period_to
    )
    ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
    DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mirror_first_chunk_document_job
AFTER INSERT OR UPDATE OF application_document_id, prepared_document_id ON document_analysis_jobs
FOR EACH ROW WHEN (NEW.profile_version = 'document-fields-qwen-v1') EXECUTE FUNCTION mirror_first_chunk_document_job();

INSERT INTO document_analysis_jobs (
    document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
    company_inn, document_type, content_type, period_from, period_to
)
SELECT document_id, application_document_id, prepared_document_id, org_id, sha256, 'document-fields-qwen-v2',
       company_inn, document_type, content_type, period_from, period_to
FROM current_document_analysis_jobs WHERE profile_version = 'document-fields-qwen-v1'
ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;

-- +goose Down
DROP TRIGGER mirror_first_chunk_document_job ON document_analysis_jobs;
DROP FUNCTION mirror_first_chunk_document_job();

-- Retain v2 evidence and give the previous worker jobs for originals uploaded under v2 only.
INSERT INTO document_analysis_jobs (
    document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
    company_inn, document_type, content_type, period_from, period_to
)
SELECT document_id, application_document_id, prepared_document_id, org_id, sha256, 'document-fields-qwen-v1',
       company_inn, document_type, content_type, period_from, period_to
FROM current_document_analysis_jobs WHERE profile_version = 'document-fields-qwen-v2'
ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;
