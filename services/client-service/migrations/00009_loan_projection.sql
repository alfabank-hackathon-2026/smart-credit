-- +goose Up
CREATE TABLE client_loans (
    id uuid PRIMARY KEY,
    application_id uuid NOT NULL UNIQUE,
    org_id uuid NOT NULL,
    bank_version bigint NOT NULL CHECK (bank_version > 0),
    status text NOT NULL CHECK (status IN ('ACTIVE', 'OVERDUE', 'REPAID', 'CLOSED')),
    opened_at timestamptz NOT NULL,
    loan jsonb NOT NULL CHECK (jsonb_typeof(loan) = 'object'),
    history jsonb NOT NULL CHECK (jsonb_typeof(history) = 'object')
);

CREATE INDEX client_loans_org_opened_idx ON client_loans (org_id, opened_at, id);
CREATE INDEX client_loans_org_status_opened_idx ON client_loans (org_id, status, opened_at, id);

CREATE TABLE client_loan_list_versions (
    org_id uuid PRIMARY KEY,
    version bigint NOT NULL CHECK (version > 0)
);

CREATE TABLE client_loan_pending_requests (
    loan_id uuid NOT NULL REFERENCES client_loans(id) ON DELETE CASCADE,
    request_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('TRANCHE', 'REPAYMENT')),
    payload jsonb NOT NULL CHECK (
        jsonb_typeof(payload) = 'object'
        AND payload ?& ARRAY['id', 'loan_id', 'status']
        AND payload->>'id' IS NOT DISTINCT FROM request_id::text
        AND payload->>'loan_id' IS NOT DISTINCT FROM loan_id::text
        AND payload->>'status' IS NOT DISTINCT FROM 'PENDING'
    ),
    PRIMARY KEY (loan_id, kind, request_id)
);

-- +goose Down
DROP TABLE client_loan_pending_requests;
DROP TABLE client_loan_list_versions;
DROP TABLE client_loans;
