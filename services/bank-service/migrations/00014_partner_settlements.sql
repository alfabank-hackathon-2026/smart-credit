-- +goose Up
ALTER TABLE cases ADD COLUMN partner_attribution jsonb;
CREATE TABLE partner_event_inbox(event_id text PRIMARY KEY,payload_hash bytea NOT NULL,received_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE partner_event_outbox(id bigserial PRIMARY KEY,event_id text UNIQUE NOT NULL,topic text NOT NULL,aggregate_id text NOT NULL,payload bytea NOT NULL,published_at timestamptz,created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX partner_event_pending ON partner_event_outbox(id) WHERE published_at IS NULL;
-- Profiles and login identities are intentionally absent: only real/mock product contracts count.
CREATE TABLE bank_product_history(id uuid PRIMARY KEY,company_inn text NOT NULL,product_kind text NOT NULL CHECK(product_kind IN ('LOAN','ACCOUNT','CARD','DEPOSIT','OTHER')),opened_at timestamptz NOT NULL,closed_at timestamptz);
CREATE INDEX bank_product_history_company ON bank_product_history(company_inn,opened_at);
CREATE TABLE bank_bonus_reservations(borrower_key text PRIMARY KEY,application_id uuid UNIQUE NOT NULL,partner_id text NOT NULL,fixed_at timestamptz NOT NULL,eligible boolean NOT NULL,created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE bank_partner_attributions(application_id uuid PRIMARY KEY,attribution jsonb NOT NULL,borrower_key text NOT NULL,eligible boolean NOT NULL,created_at timestamptz NOT NULL DEFAULT now());
-- Explicitly configured test requisites; creating an agency does not create a bank account.
CREATE TABLE bank_partner_accounts(partner_id text PRIMARY KEY,account_number text NOT NULL UNIQUE,bic text NOT NULL,recipient_name text NOT NULL,active boolean NOT NULL DEFAULT true,mock_mode text NOT NULL DEFAULT 'CONFIRM' CHECK(mock_mode IN ('CONFIRM','FAIL','UNKNOWN')),balance_kopecks bigint NOT NULL DEFAULT 0 CHECK(balance_kopecks>=0));
CREATE TABLE bank_partner_transfers(payout_id text PRIMARY KEY,statement_id text NOT NULL,partner_id text NOT NULL,amount_kopecks bigint NOT NULL CHECK(amount_kopecks>0),status text NOT NULL CHECK(status IN ('FAILED','UNKNOWN','PAID')),created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE bank_partner_transfer_attempts(payout_id text NOT NULL REFERENCES bank_partner_transfers,attempt_id text NOT NULL,status text NOT NULL CHECK(status IN ('FAILED','UNKNOWN','PAID')),reason text NOT NULL DEFAULT '',created_at timestamptz NOT NULL DEFAULT now(),PRIMARY KEY(payout_id,attempt_id));
CREATE TABLE bank_money_transfers(id uuid PRIMARY KEY,payout_id text NOT NULL UNIQUE REFERENCES bank_partner_transfers,partner_id text NOT NULL,account_number text NOT NULL,bic text NOT NULL,recipient_name text NOT NULL,amount_kopecks bigint NOT NULL CHECK(amount_kopecks>0),confirmed_at timestamptz NOT NULL DEFAULT now());
-- +goose Down
DROP TABLE bank_money_transfers,bank_partner_transfer_attempts,bank_partner_transfers,bank_partner_accounts,bank_partner_attributions,bank_bonus_reservations,bank_product_history,partner_event_outbox,partner_event_inbox;
ALTER TABLE cases DROP COLUMN partner_attribution;
