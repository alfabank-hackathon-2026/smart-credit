-- +goose Up
-- A replacement accepted by the servicing path must contain the signed schedule date.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_loan_state() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.total_disbursed < OLD.total_disbursed OR NEW.as_of_date < OLD.as_of_date
       OR NEW.application_id <> OLD.application_id OR NEW.org_id <> OLD.org_id
       OR NEW.version < OLD.version THEN
        RAISE EXCEPTION 'loan identity, limit, history or version cannot move backwards';
    END IF;
    IF NEW.limit_amount <> OLD.limit_amount THEN
        IF OLD.total_disbursed <> 0 OR NEW.total_disbursed <> 0
           OR OLD.principal_outstanding <> 0 OR NEW.principal_outstanding <> 0
           OR OLD.accrued_interest <> 0 OR NEW.accrued_interest <> 0
           OR NEW.version <> OLD.version + 1
           OR EXISTS(SELECT 1 FROM loan_transactions WHERE loan_id=OLD.id)
           OR NOT EXISTS (
               SELECT 1 FROM cases c JOIN offers o ON o.case_id=c.id
               WHERE c.id=OLD.application_id AND c.status='SIGNING'
                 AND o.status='SIGNED' AND o.signed_at IS NOT NULL
                 AND NULLIF(o.credit_terms->>'schedule_date','') IS NOT NULL
                 AND o.amount_kopecks=NEW.limit_amount
                 AND NEW.state->'loan'->'limit_amount'->>'amount_kopecks'=NEW.limit_amount::text
                 AND NEW.state->'loan'->'limit_amount'->>'currency'='RUB'
                 AND NEW.state->'loan'->>'version'=NEW.version::text
                 AND NEW.state->'loan'->>'rate_bps'=o.rate_bps::text
                 AND NEW.state->'loan'->'terms'=o.credit_terms
           ) THEN
            RAISE EXCEPTION 'loan limit change requires an unfunded signed replacement';
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_loan_state() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.total_disbursed < OLD.total_disbursed OR NEW.as_of_date < OLD.as_of_date
       OR NEW.application_id <> OLD.application_id OR NEW.org_id <> OLD.org_id
       OR NEW.version < OLD.version THEN
        RAISE EXCEPTION 'loan identity, limit, history or version cannot move backwards';
    END IF;
    IF NEW.limit_amount <> OLD.limit_amount THEN
        IF OLD.total_disbursed <> 0 OR NEW.total_disbursed <> 0
           OR OLD.principal_outstanding <> 0 OR NEW.principal_outstanding <> 0
           OR OLD.accrued_interest <> 0 OR NEW.accrued_interest <> 0
           OR NEW.version <> OLD.version + 1
           OR EXISTS(SELECT 1 FROM loan_transactions WHERE loan_id=OLD.id)
           OR NOT EXISTS (
               SELECT 1 FROM cases c JOIN offers o ON o.case_id=c.id
               WHERE c.id=OLD.application_id AND c.status='SIGNING'
                 AND o.status='SIGNED' AND o.signed_at IS NOT NULL
                 AND o.amount_kopecks=NEW.limit_amount
                 AND NEW.state->'loan'->'limit_amount'->>'amount_kopecks'=NEW.limit_amount::text
                 AND NEW.state->'loan'->'limit_amount'->>'currency'='RUB'
                 AND NEW.state->'loan'->>'version'=NEW.version::text
                 AND NEW.state->'loan'->>'rate_bps'=o.rate_bps::text
                 AND NEW.state->'loan'->'terms'=o.credit_terms
           ) THEN
            RAISE EXCEPTION 'loan limit change requires an unfunded signed replacement';
        END IF;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
