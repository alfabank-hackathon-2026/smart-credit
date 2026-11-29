-- +goose Up
CREATE TABLE counteroffer_reviews (
 case_id uuid PRIMARY KEY REFERENCES partner_cases(id),
 application_id uuid NOT NULL UNIQUE,
 route_version bigint NOT NULL DEFAULT 0,
 review_version bigint NOT NULL DEFAULT 0,
 proposal_version bigint NOT NULL DEFAULT 0,
 transport_version bigint NOT NULL DEFAULT 0,
 negotiation_id uuid,
 review_hash bytea,
 revision_hashes jsonb NOT NULL DEFAULT '{}',
 route jsonb,
 review jsonb,
 CHECK (route_version>=0 AND review_version>=0 AND proposal_version>=0 AND transport_version>=0),
 CHECK (review IS NULL OR route->>'recipient'='ASSIGNED_AGENT')
);
CREATE TABLE counteroffer_inbox (
 event_id uuid PRIMARY KEY,
 payload_hash bytea NOT NULL,
 application_id uuid NOT NULL,
 transport_version bigint NOT NULL CHECK(transport_version>0),
 UNIQUE(application_id,transport_version),
 received_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE counteroffer_receipts (
 case_id uuid NOT NULL REFERENCES partner_cases(id),
 actor_id uuid NOT NULL,
 command_key uuid NOT NULL,
 digest bytea NOT NULL,
 decision_id uuid NOT NULL UNIQUE,
 receipt jsonb NOT NULL,
 PRIMARY KEY(case_id,actor_id,command_key)
);
-- This is a transactional snapshot outbox. Triggers cover SQL administration as
-- well as HTTP assignment changes, including insertion of a missing agents row.
-- The worker converts the latest snapshot to protobuf in the stream outbox.
CREATE TABLE counteroffer_availability (
 case_id uuid PRIMARY KEY REFERENCES partner_cases(id),
 version bigint NOT NULL CHECK(version>0),
 state jsonb NOT NULL,
 checked_at timestamptz NOT NULL,
 pending boolean NOT NULL DEFAULT true
);
-- +goose StatementBegin
CREATE FUNCTION refresh_counteroffer_availability(subject uuid) RETURNS void LANGUAGE plpgsql AS $$
DECLARE c partner_cases; s jsonb; available boolean; reason text;
BEGIN
 SELECT * INTO c FROM partner_cases WHERE id=subject FOR UPDATE;
 IF NOT FOUND OR c.link IS NULL THEN RETURN; END IF;
 available := c.status='LINKED' AND c.assignee IS NOT NULL AND EXISTS (
   SELECT 1 FROM settlement_members m WHERE m.partner_id=c.partner_id
   AND m.agent_id=c.assignee AND m.active
   AND NOT EXISTS(SELECT 1 FROM agents a WHERE a.id=c.assignee AND NOT a.is_active));
 reason := CASE WHEN c.assignee IS NULL OR c.status<>'LINKED' THEN 'NO_ASSIGNEE'
                WHEN NOT available THEN 'MEMBERSHIP_INACTIVE' END;
 s := jsonb_strip_nulls(jsonb_build_object('case_id',c.id,'application_id',c.link->>'application_id',
   'partner_id',c.partner_id,'access_revision',c.access_revision,'assigned_agent_id',c.assignee,
   'available',available,'block_reason',reason));
 INSERT INTO counteroffer_availability(case_id,version,state,checked_at) VALUES(subject,1,s,clock_timestamp())
 ON CONFLICT(case_id) DO UPDATE SET version=counteroffer_availability.version+1,
 state=excluded.state,checked_at=excluded.checked_at,pending=true
 WHERE counteroffer_availability.state IS DISTINCT FROM excluded.state;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION counteroffer_case_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM refresh_counteroffer_availability(NEW.id); RETURN NEW; END;
$$;
-- +goose StatementEnd
CREATE TRIGGER counteroffer_case_changed AFTER INSERT OR UPDATE ON partner_cases
 FOR EACH ROW EXECUTE FUNCTION counteroffer_case_changed();
-- +goose StatementBegin
CREATE FUNCTION counteroffer_employee_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE subject uuid; c uuid;
BEGIN
 -- A row lock on availability also fences employee inserts when no agents row
 -- existed at the start of a command. Changes cannot commit past that command.
 IF TG_TABLE_NAME='agents' THEN subject := COALESCE(NEW.id,OLD.id);
 ELSE subject := COALESCE(NEW.agent_id,OLD.agent_id); END IF;
 FOR c IN SELECT id FROM partner_cases WHERE assignee=subject AND link IS NOT NULL ORDER BY id LOOP
   PERFORM refresh_counteroffer_availability(c);
 END LOOP;
 RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER counteroffer_agent_changed AFTER INSERT OR UPDATE OR DELETE ON agents
 FOR EACH ROW EXECUTE FUNCTION counteroffer_employee_changed();
CREATE TRIGGER counteroffer_member_changed AFTER INSERT OR UPDATE OR DELETE ON settlement_members
 FOR EACH ROW EXECUTE FUNCTION counteroffer_employee_changed();
SELECT refresh_counteroffer_availability(id) FROM partner_cases WHERE link IS NOT NULL ORDER BY id;
COMMENT ON TABLE counteroffer_reviews IS 'Safe routed review projection; independent route, bank and transport versions.';
COMMENT ON TABLE counteroffer_receipts IS 'Actor-scoped idempotency and durable authorised command receipts; access is checked on every read.';
COMMENT ON TABLE counteroffer_inbox IS 'Transactional deduplication with canonical protobuf payload hashes.';
COMMENT ON TABLE counteroffer_availability IS 'Agent availability snapshot and transactional outbox, maintained by assignment and employee triggers.';
-- +goose Down
DROP TRIGGER counteroffer_member_changed ON settlement_members;
DROP TRIGGER counteroffer_agent_changed ON agents;
DROP TRIGGER counteroffer_case_changed ON partner_cases;
DROP FUNCTION counteroffer_employee_changed();
DROP FUNCTION counteroffer_case_changed();
DROP FUNCTION refresh_counteroffer_availability(uuid);
DROP TABLE counteroffer_availability,counteroffer_receipts,counteroffer_inbox,counteroffer_reviews;
