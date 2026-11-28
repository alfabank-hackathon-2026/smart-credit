SELECT id AS agent_id FROM users
WHERE email = 'agent@smart-credit.test' AND role = 'AGENT' AND is_active
\gset
\connect agent_db
INSERT INTO agents (id, is_active) VALUES (:'agent_id', true)
ON CONFLICT (id) DO NOTHING;

INSERT INTO agents(id,is_active) VALUES
 ('40000000-0000-4000-8000-000000000002',true),
 ('40000000-0000-4000-8000-000000000003',true)
ON CONFLICT(id) DO NOTHING;
INSERT INTO settlement_partners(id,legal_name) VALUES
 ('50000000-0000-4000-8000-000000000001','ООО «Демо Партнёр»'),
 ('50000000-0000-4000-8000-000000000002','ООО «Второе агентство»')
ON CONFLICT(id) DO NOTHING;
INSERT INTO settlement_members(agent_id,partner_id,display_name,role) VALUES
 (:'agent_id','50000000-0000-4000-8000-000000000001','Анна Соколова','MANAGER'),
 ('40000000-0000-4000-8000-000000000002','50000000-0000-4000-8000-000000000001','Дмитрий Волков','MEMBER'),
 ('40000000-0000-4000-8000-000000000003','50000000-0000-4000-8000-000000000002','Мария Иванова','MANAGER')
ON CONFLICT DO NOTHING;
