-- +goose Up
-- Old API instances can still upload or apply a prepared document during rollout.
-- Keep both queues independent so an old lease cannot publish a new report.
-- +goose StatementBegin
CREATE FUNCTION mirror_pre_qwen_document_job() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO document_analysis_jobs (
        document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
        company_inn, document_type, content_type, period_from, period_to
    ) VALUES (
        NEW.document_id, NEW.application_document_id, NEW.prepared_document_id, NEW.org_id, NEW.sha256,
        'document-fields-qwen-v1', NEW.company_inn, NEW.document_type, NEW.content_type, NEW.period_from, NEW.period_to
    )
    ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
    DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mirror_pre_qwen_document_job
AFTER INSERT OR UPDATE OF application_document_id, prepared_document_id ON document_analysis_jobs
FOR EACH ROW WHEN (NEW.profile_version IN ('statement-checks-v2','business-plan-ocr-v1')) EXECUTE FUNCTION mirror_pre_qwen_document_job();

INSERT INTO document_analysis_jobs (
    document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
    company_inn, document_type, content_type, period_from, period_to
)
SELECT document_id, application_document_id, prepared_document_id, org_id, sha256, 'document-fields-qwen-v1',
       company_inn, document_type, content_type, period_from, period_to
FROM current_document_analysis_jobs WHERE profile_version IN ('statement-checks-v2','business-plan-ocr-v1') AND profile_version=document_analysis_profile_v3(document_type,content_type)
ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;

-- +goose Down
DROP TRIGGER mirror_pre_qwen_document_job ON document_analysis_jobs;
DROP FUNCTION mirror_pre_qwen_document_job();

-- Retain model evidence and restore the previous profile on rollback.
INSERT INTO document_analysis_jobs (
    document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
    company_inn, document_type, content_type, period_from, period_to
)
SELECT document_id, application_document_id, prepared_document_id, org_id, sha256, document_analysis_profile_v3(document_type,content_type),
       company_inn, document_type, content_type, period_from, period_to
FROM current_document_analysis_jobs WHERE profile_version = 'document-fields-qwen-v1'
ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;
