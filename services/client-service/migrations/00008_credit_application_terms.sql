-- +goose Up
ALTER TABLE applications
    ADD COLUMN credit_request jsonb CHECK (jsonb_typeof(credit_request) = 'object'),
    ADD COLUMN securities jsonb CHECK (jsonb_typeof(securities) = 'array'),
    ADD COLUMN loan_id uuid;

ALTER TABLE offers ADD COLUMN credit_terms jsonb CHECK (jsonb_typeof(credit_terms) = 'object');

ALTER TABLE products
    ADD COLUMN financing_modes text[] CHECK (
        cardinality(financing_modes) > 0 AND financing_modes <@ ARRAY['SINGLE','NON_REVOLVING_LINE']::text[]
    ),
    ADD COLUMN security_kinds text[] CHECK (security_kinds <@ ARRAY['GUARANTEE','COLLATERAL']::text[]);

ALTER TABLE application_documents DROP CONSTRAINT application_documents_document_type_check;
ALTER TABLE application_documents ADD CONSTRAINT application_documents_document_type_check CHECK (document_type IN (
    'BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT','MANAGEMENT_REPORT','TAX_DECLARATION_USN',
    'TAX_DECLARATION_3NDFL','INCOME_LEDGER','PATENT','RECEIVABLES_PAYABLES','GUARANTEE_AGREEMENT','COLLATERAL_DOCUMENT'));
ALTER TABLE products DROP CONSTRAINT products_required_document_types_check;
ALTER TABLE products ADD CONSTRAINT products_required_document_types_check CHECK (required_document_types <@ ARRAY[
    'BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT','MANAGEMENT_REPORT','TAX_DECLARATION_USN',
    'TAX_DECLARATION_3NDFL','INCOME_LEDGER','PATENT','RECEIVABLES_PAYABLES','GUARANTEE_AGREEMENT','COLLATERAL_DOCUMENT']::text[]
    AND array_position(required_document_types,NULL) IS NULL);
ALTER TABLE info_requests DROP CONSTRAINT info_requests_required_document_types_check;
ALTER TABLE info_requests ADD CONSTRAINT info_requests_required_document_types_check CHECK (required_document_types <@ ARRAY[
    'BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT','MANAGEMENT_REPORT','TAX_DECLARATION_USN',
    'TAX_DECLARATION_3NDFL','INCOME_LEDGER','PATENT','RECEIVABLES_PAYABLES','GUARANTEE_AGREEMENT','COLLATERAL_DOCUMENT']::text[]
    AND array_position(required_document_types,NULL) IS NULL);

-- +goose Down
ALTER TABLE info_requests DROP CONSTRAINT info_requests_required_document_types_check;
ALTER TABLE info_requests ADD CONSTRAINT info_requests_required_document_types_check CHECK (required_document_types <@ ARRAY[
    'BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT','MANAGEMENT_REPORT','TAX_DECLARATION_USN',
    'TAX_DECLARATION_3NDFL','INCOME_LEDGER','PATENT','RECEIVABLES_PAYABLES']::text[]
    AND array_position(required_document_types,NULL) IS NULL);
ALTER TABLE products DROP CONSTRAINT products_required_document_types_check;
ALTER TABLE products ADD CONSTRAINT products_required_document_types_check CHECK (required_document_types <@ ARRAY[
    'BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT','MANAGEMENT_REPORT','TAX_DECLARATION_USN',
    'TAX_DECLARATION_3NDFL','INCOME_LEDGER','PATENT','RECEIVABLES_PAYABLES']::text[]
    AND array_position(required_document_types,NULL) IS NULL);
ALTER TABLE application_documents DROP CONSTRAINT application_documents_document_type_check;
ALTER TABLE application_documents ADD CONSTRAINT application_documents_document_type_check CHECK (document_type IN (
    'BANK_STATEMENT','BUSINESS_PLAN','ACCOUNTING_REPORT','MANAGEMENT_REPORT','TAX_DECLARATION_USN',
    'TAX_DECLARATION_3NDFL','INCOME_LEDGER','PATENT','RECEIVABLES_PAYABLES'));

ALTER TABLE products DROP COLUMN financing_modes, DROP COLUMN security_kinds;
ALTER TABLE offers DROP COLUMN credit_terms;
ALTER TABLE applications DROP COLUMN credit_request, DROP COLUMN securities, DROP COLUMN loan_id;
