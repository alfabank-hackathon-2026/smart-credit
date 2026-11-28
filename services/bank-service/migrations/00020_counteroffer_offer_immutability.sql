-- +goose Up
-- Freeze financial storage behind the immutable revision, including the final copy.
-- Status, acceptance and signature continue through their existing paths.
-- +goose StatementBegin
CREATE FUNCTION bank_counteroffer_offer_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (EXISTS(SELECT 1 FROM bank_counteroffer_revisions WHERE bank_offer_id=OLD.id)
     OR OLD.source_negotiation_id IS NOT NULL)
 AND ROW(NEW.id,NEW.case_id,NEW.decision_id,NEW.kind,NEW.product_id,NEW.product_version,
         NEW.product_name,NEW.amount_kopecks,NEW.term_months,NEW.rate_bps,NEW.explanation,
         NEW.expires_at,NEW.credit_terms,NEW.source_negotiation_id,NEW.source_proposal_version,NEW.source_decision_id)
 IS DISTINCT FROM
     ROW(OLD.id,OLD.case_id,OLD.decision_id,OLD.kind,OLD.product_id,OLD.product_version,
         OLD.product_name,OLD.amount_kopecks,OLD.term_months,OLD.rate_bps,OLD.explanation,
         OLD.expires_at,OLD.credit_terms,OLD.source_negotiation_id,OLD.source_proposal_version,OLD.source_decision_id)
 THEN RAISE EXCEPTION 'counteroffer financial terms are immutable'; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER bank_counteroffer_offer_immutable BEFORE UPDATE ON offers
 FOR EACH ROW EXECUTE FUNCTION bank_counteroffer_offer_immutable();

-- +goose Down
DROP TRIGGER bank_counteroffer_offer_immutable ON offers;
DROP FUNCTION bank_counteroffer_offer_immutable();
