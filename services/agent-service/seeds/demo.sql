SELECT id AS agent_id FROM users
WHERE email = 'agent@smart-credit.test' AND role = 'AGENT' AND is_active
\gset
\connect agent_db
INSERT INTO agents (id, is_active) VALUES (:'agent_id', true)
ON CONFLICT (id) DO NOTHING;
