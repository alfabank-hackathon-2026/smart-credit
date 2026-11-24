-- +goose Up
ALTER TABLE client_loans
    ADD COLUMN command_version bigint NOT NULL DEFAULT 0 CHECK (command_version >= 0);

ALTER TABLE client_loans ADD CONSTRAINT client_loans_org_id_id_key UNIQUE (org_id, id);

CREATE TABLE client_loan_commands (
    org_id uuid NOT NULL,
    loan_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('TRANCHE', 'REPAYMENT')),
    idempotency_key uuid NOT NULL,
    request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
    response_body jsonb NOT NULL CHECK (jsonb_typeof(response_body) = 'object'),
    response_version bigint NOT NULL CHECK (response_version > 0),
    PRIMARY KEY (org_id, loan_id, kind, idempotency_key),
    FOREIGN KEY (org_id, loan_id) REFERENCES client_loans (org_id, id)
);

ALTER TABLE outbox
    DROP CONSTRAINT outbox_aggregate_id_fkey,
    DROP CONSTRAINT outbox_aggregate_id_aggregate_version_key,
    DROP CONSTRAINT outbox_event_type_check,
    ADD COLUMN aggregate_type text NOT NULL DEFAULT 'APPLICATION',
    ADD COLUMN application_id uuid GENERATED ALWAYS AS
        (CASE WHEN aggregate_type = 'APPLICATION' THEN aggregate_id END) STORED REFERENCES applications(id),
    ADD COLUMN loan_id uuid GENERATED ALWAYS AS
        (CASE WHEN aggregate_type = 'Loan' THEN aggregate_id END) STORED REFERENCES client_loans(id),
    ADD CONSTRAINT outbox_aggregate_version_key UNIQUE (aggregate_type, aggregate_id, aggregate_version),
    ADD CONSTRAINT outbox_event_type_check CHECK (
        (aggregate_type = 'APPLICATION' AND event_type IN (
            'ApplicationSubmitted', 'InfoProvided', 'OfferAccepted', 'OfferDeclined', 'ContractSigned', 'ApplicationCancelled'
        )) OR (aggregate_type = 'Loan' AND event_type IN ('TrancheRequested', 'RepaymentRequested'))
    );

DROP INDEX outbox_aggregate_pending_idx;
CREATE INDEX outbox_aggregate_pending_idx
    ON outbox (aggregate_type, aggregate_id, aggregate_version) WHERE published_at IS NULL;

-- +goose Down
-- The original constraints reject a downgrade while loan events remain in the outbox.
DROP INDEX outbox_aggregate_pending_idx;
ALTER TABLE outbox
    DROP CONSTRAINT outbox_aggregate_version_key,
    DROP CONSTRAINT outbox_event_type_check,
    DROP COLUMN loan_id,
    DROP COLUMN application_id,
    DROP COLUMN aggregate_type,
    ADD CONSTRAINT outbox_aggregate_id_fkey FOREIGN KEY (aggregate_id) REFERENCES applications(id),
    ADD CONSTRAINT outbox_aggregate_id_aggregate_version_key UNIQUE (aggregate_id, aggregate_version),
    ADD CONSTRAINT outbox_event_type_check CHECK (event_type IN (
        'ApplicationSubmitted', 'InfoProvided', 'OfferAccepted', 'OfferDeclined', 'ContractSigned', 'ApplicationCancelled'
    ));
CREATE INDEX outbox_aggregate_pending_idx
    ON outbox (aggregate_id, aggregate_version) WHERE published_at IS NULL;

DROP TABLE client_loan_commands;
ALTER TABLE client_loans DROP CONSTRAINT client_loans_org_id_id_key, DROP COLUMN command_version;
