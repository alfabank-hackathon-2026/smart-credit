-- +goose Up
-- The registry is provisioned by the bank. A company form is editable by the
-- borrower and cannot establish the INN used to resolve an invitation.
ALTER TABLE borrower_mandates ADD COLUMN verified_inn text;
UPDATE borrower_mandates AS m SET verified_inn=demo.inn
FROM (VALUES
    (1, '7707083893'),
    (2, '990000000115'),
    (3, '1111111117'),
    (4, '7810755500'),
    (5, '6671160003'),
    (6, '9876543210'),
    (7, '9900000024'),
    (8, '9900000031'),
    (9, '5401010012'),
    (101, '9900001010'),
    (102, '9900001028'),
    (103, '9900001035'),
    (104, '9900001042'),
    (105, '9900001050'),
    (106, '9900001067'),
    (107, '9900001074'),
    (108, '9900001081'),
    (109, '9900001099'),
    (110, '9900001109'),
    (111, '9900001116'),
    (112, '9900001123')
) AS demo(n,inn)
WHERE m.org_id=('20000000-0000-4000-8000-' || lpad(n::text,12,'0'))::uuid;
ALTER TABLE borrower_mandates ALTER COLUMN verified_inn SET NOT NULL,
    ADD CHECK (verified_inn ~ '^([0-9]{10}|[0-9]{12})$');

-- +goose Down
ALTER TABLE borrower_mandates DROP COLUMN verified_inn;
