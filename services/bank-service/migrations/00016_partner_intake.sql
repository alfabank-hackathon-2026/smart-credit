-- +goose Up
-- Pre-submission scope for the same immutable attribution used by the settlement ledger.
ALTER TABLE bank_partner_attributions ADD COLUMN org_id uuid;
UPDATE bank_partner_attributions a SET org_id=c.org_id FROM cases c WHERE c.id=a.application_id;
CREATE TABLE partner_intakes (
    application_id uuid PRIMARY KEY REFERENCES bank_partner_attributions(application_id),
    product_id uuid NOT NULL,
    product_version bigint NOT NULL CHECK (product_version > 0),
    dossier_version bigint NOT NULL CHECK (dossier_version > 0),
    snapshot_hash bytea NOT NULL CHECK (octet_length(snapshot_hash) = 32),
    collection jsonb NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE partner_intakes IS 'Early dossier and collection state visible to authorized analysts before formal submission.';

-- +goose Down
DROP TABLE partner_intakes;
ALTER TABLE bank_partner_attributions DROP COLUMN org_id;
