-- +goose Up
CREATE TABLE agent_coin_ledger (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    assistance_id uuid NOT NULL REFERENCES assistance_requests (assistance_id),
    application_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    assignment_id uuid NOT NULL,
    grant_id uuid NOT NULL,
    resource_id uuid NOT NULL,
    stage text NOT NULL,
    reason text NOT NULL,
    amount integer NOT NULL,
    rule_version integer NOT NULL CHECK (rule_version > 0),
    occurred_at timestamptz NOT NULL,
    UNIQUE (application_id, stage),
    CHECK ((stage = 'SUBMISSION' AND reason = 'PREPARED_APPLICATION_SUBMITTED' AND amount = 60)
        OR (stage = 'TERMINAL' AND reason IN ('LOAN_DISBURSED', 'APPLICATION_REJECTED') AND amount = 40))
);
CREATE INDEX agent_coin_ledger_page_idx ON agent_coin_ledger (agent_id, occurred_at DESC, id DESC);

-- Source facts are emitted by client-service with the grant active at the action.
-- Its cumulative snapshots can arrive repeatedly or out of order.
CREATE VIEW agent_coin_milestones AS
SELECT a.assistance_id, a.close_reason, m.*
FROM assistance_requests a
CROSS JOIN LATERAL jsonb_to_recordset(a.milestones) AS m(
    application_id uuid, agent_id uuid, assignment_id uuid, grant_id uuid,
    resource_id uuid, stage text, confirmed_by uuid, occurred_at timestamptz
);

-- +goose StatementBegin
CREATE FUNCTION record_agent_coins(subject uuid) RETURNS void LANGUAGE sql AS $$
    INSERT INTO agent_coin_ledger
        (assistance_id, application_id, agent_id, assignment_id, grant_id, resource_id,
         stage, reason, amount, rule_version, occurred_at)
    SELECT s.assistance_id, s.application_id, s.agent_id, s.assignment_id, s.grant_id, s.resource_id,
           'SUBMISSION', 'PREPARED_APPLICATION_SUBMITTED', 60, 1, s.occurred_at
    FROM agent_coin_milestones s
    WHERE s.assistance_id = subject AND s.stage = 'APPLICATION_SUBMITTED' AND s.confirmed_by IS NOT NULL
      AND EXISTS (
          SELECT FROM agent_coin_milestones p
          WHERE p.assistance_id = subject AND p.application_id = s.application_id
            AND (p.agent_id, p.assignment_id, p.grant_id) = (s.agent_id, s.assignment_id, s.grant_id)
            AND p.stage IN ('RECOMMENDATION_ACCEPTED', 'PACKAGE_APPLIED')
            AND p.confirmed_by IS NOT NULL AND p.occurred_at <= s.occurred_at
      )
    ORDER BY s.occurred_at, s.resource_id
    ON CONFLICT (application_id, stage) DO NOTHING;

    INSERT INTO agent_coin_ledger
        (assistance_id, application_id, agent_id, assignment_id, grant_id, resource_id,
         stage, reason, amount, rule_version, occurred_at)
    SELECT t.assistance_id, t.application_id, t.agent_id, t.assignment_id, t.grant_id, t.resource_id,
           'TERMINAL', CASE t.stage WHEN 'APPLICATION_DISBURSED' THEN 'LOAN_DISBURSED'
               ELSE 'APPLICATION_REJECTED' END, 40, 1, t.occurred_at
    FROM agent_coin_milestones t
    JOIN agent_coin_ledger earned ON earned.application_id = t.application_id AND earned.stage = 'SUBMISSION'
        AND earned.assistance_id = t.assistance_id AND earned.agent_id = t.agent_id
        AND earned.assignment_id = t.assignment_id AND earned.grant_id = t.grant_id
        AND earned.occurred_at <= t.occurred_at
    WHERE t.assistance_id = subject AND t.stage IN ('APPLICATION_DISBURSED', 'APPLICATION_REJECTED')
      AND (t.close_reason IS NULL OR t.close_reason = 'APPLICATION_TERMINAL')
    ORDER BY t.occurred_at, t.resource_id
    ON CONFLICT (application_id, stage) DO NOTHING;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION reject_coin_rewrite() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'coin ledger entries are immutable';
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER agent_coin_ledger_immutable BEFORE UPDATE OR DELETE ON agent_coin_ledger
FOR EACH ROW EXECUTE FUNCTION reject_coin_rewrite();

-- +goose StatementBegin
CREATE FUNCTION record_projected_agent_coins() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM record_agent_coins(NEW.assistance_id);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER assistance_projected_coins AFTER INSERT OR UPDATE OF milestones ON assistance_requests
FOR EACH ROW WHEN (NEW.milestones <> '[]'::jsonb) EXECUTE FUNCTION record_projected_agent_coins();

-- Replay existing snapshots under the same rule as the live consumer.
-- +goose StatementBegin
DO $$
DECLARE subject uuid;
BEGIN
    FOR subject IN
        SELECT assistance_id FROM agent_coin_milestones WHERE stage = 'APPLICATION_SUBMITTED'
        GROUP BY assistance_id ORDER BY min(occurred_at), assistance_id
    LOOP
        PERFORM record_agent_coins(subject);
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER assistance_projected_coins ON assistance_requests;
DROP FUNCTION record_projected_agent_coins();
DROP TRIGGER agent_coin_ledger_immutable ON agent_coin_ledger;
DROP FUNCTION reject_coin_rewrite();
DROP FUNCTION record_agent_coins(uuid);
DROP VIEW agent_coin_milestones;
DROP TABLE agent_coin_ledger;
