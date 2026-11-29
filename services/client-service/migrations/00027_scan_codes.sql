-- +goose Up
-- Give PDF business plans their own OCR profile; existing statement results stay current.
-- +goose StatementBegin
CREATE FUNCTION document_analysis_profile_v3(kind text, media text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
 SELECT CASE WHEN kind='BUSINESS_PLAN' AND lower(trim(split_part(COALESCE(media,''),';',1))) IN ('application/pdf','application/octet-stream','')
             THEN 'business-plan-ocr-v1' ELSE 'statement-checks-v2' END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION mirror_v2_scan_job() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO document_analysis_jobs (
        document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
        company_inn, document_type, content_type, period_from, period_to
    ) VALUES (
        NEW.document_id, NEW.application_document_id, NEW.prepared_document_id, NEW.org_id, NEW.sha256,
        'business-plan-ocr-v1', NEW.company_inn, NEW.document_type, NEW.content_type, NEW.period_from, NEW.period_to
    )
    ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
    DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mirror_v2_scan_job
AFTER INSERT OR UPDATE OF application_document_id, prepared_document_id ON document_analysis_jobs
FOR EACH ROW WHEN (NEW.profile_version = 'statement-checks-v2' AND document_analysis_profile_v3(NEW.document_type, NEW.content_type) = 'business-plan-ocr-v1') EXECUTE FUNCTION mirror_v2_scan_job();

INSERT INTO document_analysis_jobs (
    document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
    company_inn, document_type, content_type, period_from, period_to
)
SELECT document_id, application_document_id, prepared_document_id, org_id, sha256, 'business-plan-ocr-v1',
       company_inn, document_type, content_type, period_from, period_to
FROM current_document_analysis_jobs WHERE profile_version = 'statement-checks-v2' AND document_analysis_profile_v3(document_type,content_type) = 'business-plan-ocr-v1'
ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;

-- +goose Down
DROP TRIGGER mirror_v2_scan_job ON document_analysis_jobs;
DROP FUNCTION mirror_v2_scan_job();

-- Keep past reports and queue any originals uploaded only under the new profile on rollback.
INSERT INTO document_analysis_jobs (
    document_id, application_document_id, prepared_document_id, org_id, sha256, profile_version,
    company_inn, document_type, content_type, period_from, period_to
)
SELECT document_id, application_document_id, prepared_document_id, org_id, sha256, 'statement-checks-v2',
       company_inn, document_type, content_type, period_from, period_to
FROM current_document_analysis_jobs WHERE profile_version = 'business-plan-ocr-v1'
ON CONFLICT (document_id, sha256, profile_version, org_id, company_inn, document_type, content_type, period_from, period_to)
DO UPDATE SET application_document_id = EXCLUDED.application_document_id, prepared_document_id = EXCLUDED.prepared_document_id;

DROP FUNCTION document_analysis_profile_v3(text,text);
