-- +goose Up
ALTER TABLE products DROP CONSTRAINT products_required_document_types_check;
ALTER TABLE products ADD CONSTRAINT products_required_document_types_check CHECK (
    required_document_types <@ ARRAY['BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT',
    'MANAGEMENT_REPORT','TAX_DECLARATION_USN','TAX_DECLARATION_3NDFL','INCOME_LEDGER',
    'PATENT','RECEIVABLES_PAYABLES','GUARANTEE_AGREEMENT','COLLATERAL_DOCUMENT']::text[]);
ALTER TABLE info_requests ADD CONSTRAINT info_requests_document_types_check CHECK (
    required_document_types <@ ARRAY['BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT',
    'MANAGEMENT_REPORT','TAX_DECLARATION_USN','TAX_DECLARATION_3NDFL','INCOME_LEDGER',
    'PATENT','RECEIVABLES_PAYABLES','GUARANTEE_AGREEMENT','COLLATERAL_DOCUMENT']::text[]) NOT VALID;
ALTER TABLE offers ADD COLUMN credit_terms jsonb;

CREATE TABLE application_securities (
    id uuid PRIMARY KEY,
    application_id uuid NOT NULL REFERENCES cases(id),
    position integer NOT NULL CHECK (position >= 0),
    kind text NOT NULL CHECK (kind IN ('GUARANTEE','COLLATERAL')),
    submission jsonb NOT NULL CHECK (jsonb_typeof(submission)='object'),
    status text NOT NULL CHECK (status IN ('PENDING','VERIFIED','REJECTED')),
    public_reason text,
    UNIQUE(application_id, position),
    CHECK (status <> 'REJECTED' OR (public_reason IS NOT NULL AND length(public_reason) BETWEEN 1 AND 500))
);

CREATE TABLE loans (
    id uuid PRIMARY KEY,
    application_id uuid NOT NULL UNIQUE REFERENCES cases(id),
    org_id uuid NOT NULL,
    version bigint NOT NULL CHECK (version BETWEEN 1 AND 9007199254740991),
    state jsonb NOT NULL CHECK (jsonb_typeof(state)='object'),
    limit_amount bigint NOT NULL CHECK (limit_amount BETWEEN 1 AND 9007199254740991),
    total_disbursed bigint NOT NULL CHECK (total_disbursed >= 0 AND total_disbursed <= limit_amount),
    reserved_amount bigint NOT NULL CHECK (reserved_amount >= 0 AND reserved_amount <= limit_amount-total_disbursed),
    principal_outstanding bigint NOT NULL CHECK (principal_outstanding BETWEEN 0 AND total_disbursed),
    accrued_interest bigint NOT NULL CHECK (accrued_interest BETWEEN 0 AND 9007199254740991),
    as_of_date date NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(application_id,id)
);
ALTER TABLE cases ADD COLUMN loan_id uuid UNIQUE;
ALTER TABLE cases ADD CONSTRAINT cases_loan_application_fk FOREIGN KEY(id,loan_id) REFERENCES loans(application_id,id);

CREATE TABLE loan_requests (
    id uuid PRIMARY KEY,
    loan_id uuid NOT NULL REFERENCES loans(id),
    kind text NOT NULL CHECK (kind IN ('TRANCHE','SCHEDULED','EARLY_PARTIAL','EARLY_FULL')),
    amount bigint NOT NULL CHECK (amount BETWEEN 1 AND 9007199254740991),
    status text NOT NULL CHECK (status IN ('PENDING','DISBURSED','POSTED','REJECTED')),
    principal_applied bigint NOT NULL DEFAULT 0 CHECK (principal_applied >= 0),
    interest_applied bigint NOT NULL DEFAULT 0 CHECK (interest_applied >= 0),
    public_reason text,
    requested_at timestamptz NOT NULL,
    processed_at timestamptz,
    CHECK (status <> 'REJECTED' OR (public_reason IS NOT NULL AND length(public_reason) BETWEEN 1 AND 500)),
    UNIQUE(loan_id,id),
    CHECK (status <> 'POSTED' OR amount=principal_applied+interest_applied),
    CHECK ((kind='TRANCHE' AND status <> 'POSTED') OR (kind<>'TRANCHE' AND status<>'DISBURSED'))
);
CREATE INDEX loan_requests_order ON loan_requests(loan_id,requested_at,id);
CREATE TABLE loan_schedule (
    id uuid PRIMARY KEY,
    loan_id uuid NOT NULL REFERENCES loans(id),
    due_date date NOT NULL,
    principal_due bigint NOT NULL CHECK (principal_due>=0),
    interest_due bigint NOT NULL CHECK (interest_due>=0),
    principal_paid bigint NOT NULL CHECK (principal_paid BETWEEN 0 AND principal_due),
    interest_paid bigint NOT NULL CHECK (interest_paid BETWEEN 0 AND interest_due)
);
CREATE INDEX loan_schedule_order ON loan_schedule(loan_id,due_date,id);
CREATE TABLE loan_transactions (
    id uuid PRIMARY KEY,
    loan_id uuid NOT NULL REFERENCES loans(id),
    kind text NOT NULL CHECK (kind IN ('DISBURSEMENT','INTEREST_ACCRUAL','REPAYMENT')),
    amount bigint NOT NULL CHECK (amount BETWEEN 0 AND 9007199254740991),
    principal_component bigint NOT NULL CHECK (principal_component>=0),
    interest_component bigint NOT NULL CHECK (interest_component>=0),
    business_date date NOT NULL,
    posted_at timestamptz NOT NULL,
    request_id uuid,
    FOREIGN KEY(loan_id,request_id) REFERENCES loan_requests(loan_id,id),
    CHECK (amount=principal_component+interest_component),
    CHECK ((kind='INTEREST_ACCRUAL' AND request_id IS NULL AND principal_component=0)
        OR (kind='DISBURSEMENT' AND request_id IS NOT NULL AND interest_component=0)
        OR (kind='REPAYMENT' AND request_id IS NOT NULL))
);
CREATE UNIQUE INDEX loan_interest_once ON loan_transactions(loan_id,business_date) WHERE kind='INTEREST_ACCRUAL';
CREATE UNIQUE INDEX loan_request_post_once ON loan_transactions(request_id) WHERE request_id IS NOT NULL;
-- +goose StatementBegin
CREATE FUNCTION immutable_loan_history() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'loan history is immutable'; END $$;
-- +goose StatementEnd
CREATE TRIGGER immutable_loan_transactions BEFORE UPDATE OR DELETE ON loan_transactions
FOR EACH ROW EXECUTE FUNCTION immutable_loan_history();
CREATE TABLE loan_audit (
    id uuid PRIMARY KEY,
    loan_id uuid NOT NULL REFERENCES loans(id),
    version bigint NOT NULL CHECK(version>0),
    action text NOT NULL,
    actor_id uuid,
    correlation_id text NOT NULL,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(loan_id,version)
);
CREATE TRIGGER immutable_loan_audit BEFORE UPDATE OR DELETE ON loan_audit
FOR EACH ROW EXECUTE FUNCTION immutable_loan_history();
CREATE TABLE loan_processed_events (
    event_id uuid PRIMARY KEY,
    loan_id uuid NOT NULL REFERENCES loans(id),
    command_version bigint NOT NULL CHECK(command_version>0),
    fingerprint bytea NOT NULL CHECK(octet_length(fingerprint)=32),
    UNIQUE(loan_id,command_version)
);
CREATE TABLE loan_idempotency (
    org_id uuid NOT NULL,
    resource_id uuid NOT NULL,
    operation text NOT NULL,
    key uuid NOT NULL,
    fingerprint bytea NOT NULL CHECK(octet_length(fingerprint)=32),
    response jsonb NOT NULL,
    version bigint NOT NULL,
    PRIMARY KEY(org_id,resource_id,operation,key)
);
CREATE TABLE loan_outbox (
    event_id uuid PRIMARY KEY,
    topic text NOT NULL DEFAULT 'bank.events' CHECK(topic='bank.events'),
    aggregate_id text NOT NULL,
    aggregate_version bigint NOT NULL CHECK(aggregate_version>0),
    payload bytea NOT NULL CHECK(octet_length(payload) BETWEEN 1 AND 1048576),
    traceparent text NOT NULL DEFAULT '',
    tracestate text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    published_at timestamptz,
    UNIQUE(aggregate_id,aggregate_version)
);
CREATE INDEX loan_outbox_pending ON loan_outbox(created_at,event_id) WHERE published_at IS NULL;

-- +goose StatementBegin
CREATE FUNCTION guard_loan_state() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.total_disbursed < OLD.total_disbursed OR NEW.as_of_date < OLD.as_of_date
       OR NEW.application_id <> OLD.application_id OR NEW.org_id <> OLD.org_id
       OR NEW.limit_amount <> OLD.limit_amount OR NEW.version < OLD.version THEN
        RAISE EXCEPTION 'loan identity, limit, history or version cannot move backwards';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER guard_loan_state BEFORE UPDATE ON loans FOR EACH ROW EXECUTE FUNCTION guard_loan_state();
-- +goose StatementBegin
CREATE FUNCTION check_loan_financials() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target uuid;
    l loans%ROWTYPE;
    disbursed numeric;
    principal numeric;
    interest numeric;
    reserved numeric;
BEGIN
    IF TG_TABLE_NAME='loans' THEN target := NEW.id; ELSE target := NEW.loan_id; END IF;
    SELECT * INTO STRICT l FROM loans WHERE id=target;
    SELECT COALESCE(sum(amount) FILTER(WHERE kind='DISBURSEMENT'),0),
           COALESCE(sum(CASE WHEN kind='DISBURSEMENT' THEN principal_component WHEN kind='REPAYMENT' THEN -principal_component ELSE 0 END),0),
           COALESCE(sum(CASE WHEN kind='INTEREST_ACCRUAL' THEN interest_component WHEN kind='REPAYMENT' THEN -interest_component ELSE 0 END),0)
      INTO disbursed,principal,interest FROM loan_transactions WHERE loan_id=target;
    SELECT COALESCE(sum(amount),0) INTO reserved FROM loan_requests WHERE loan_id=target AND kind='TRANCHE' AND status='PENDING';
    IF l.total_disbursed <> disbursed OR l.principal_outstanding <> principal
       OR l.accrued_interest <> interest OR l.reserved_amount <> reserved THEN
        RAISE EXCEPTION 'loan balance does not match immutable postings and reservations';
    END IF;
    IF (SELECT count(*) FROM loan_requests WHERE loan_id=target AND kind='TRANCHE')>100
       OR (SELECT count(*) FROM loan_requests WHERE loan_id=target AND kind<>'TRANCHE')>100 THEN
        RAISE EXCEPTION 'loan request limit exceeded';
    END IF;
    IF l.state->'loan'->'terms'->>'financing_mode'='SINGLE'
       AND (SELECT count(*) FROM loan_transactions WHERE loan_id=target AND kind='DISBURSEMENT')>1 THEN
        RAISE EXCEPTION 'single loan may be disbursed only once';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER check_loan_balances AFTER INSERT OR UPDATE ON loans DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_loan_financials();
CREATE CONSTRAINT TRIGGER check_loan_postings AFTER INSERT ON loan_transactions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_loan_financials();
CREATE CONSTRAINT TRIGGER check_loan_reservations AFTER INSERT OR UPDATE ON loan_requests DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_loan_financials();
-- +goose StatementBegin
CREATE FUNCTION guard_accepted_offer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status IN ('ACCEPTED','SIGNED') AND (
        NEW.case_id<>OLD.case_id OR NEW.product_id<>OLD.product_id
        OR NEW.product_version<>OLD.product_version OR NEW.amount_kopecks<>OLD.amount_kopecks
        OR NEW.term_months<>OLD.term_months OR NEW.rate_bps<>OLD.rate_bps
        OR NEW.credit_terms IS DISTINCT FROM OLD.credit_terms) THEN
        RAISE EXCEPTION 'accepted offer terms are immutable';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER guard_accepted_offer BEFORE UPDATE ON offers FOR EACH ROW EXECUTE FUNCTION guard_accepted_offer();

-- +goose Down
DROP TABLE loan_outbox,loan_idempotency,loan_processed_events,loan_audit,loan_transactions,loan_schedule,loan_requests;
ALTER TABLE cases DROP COLUMN loan_id;
DROP TABLE loans,application_securities;
DROP FUNCTION immutable_loan_history(),guard_loan_state(),check_loan_financials();
DROP TRIGGER guard_accepted_offer ON offers;
DROP FUNCTION guard_accepted_offer();
ALTER TABLE offers DROP COLUMN credit_terms;
ALTER TABLE info_requests DROP CONSTRAINT info_requests_document_types_check;
ALTER TABLE products DROP CONSTRAINT products_required_document_types_check;
ALTER TABLE products ADD CONSTRAINT products_required_document_types_check CHECK (
    required_document_types <@ ARRAY['BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT',
    'MANAGEMENT_REPORT','TAX_DECLARATION_USN','TAX_DECLARATION_3NDFL','INCOME_LEDGER',
    'PATENT','RECEIVABLES_PAYABLES']::text[]);
