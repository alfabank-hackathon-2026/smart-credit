"""Emit a one-time psql transaction for an unpublished document-analysis v20 database."""
from pathlib import Path


MIGRATIONS = Path(__file__).resolve().parents[1] / "services" / "client-service" / "migrations"
PARTNER_FILES = (
    "00020_partner_origination.sql",
    "00021_partner_registry.sql",
    "00022_partner_transport.sql",
)


def up_sql(filename):
    script = (MIGRATIONS / filename).read_text(encoding="utf-8")
    up, down = "-- +goose Up\n", "\n-- +goose Down\n"
    if not script.startswith(up) or script.count(down) != 1:
        raise ValueError(f"Unexpected migration format: {filename}")
    return script[len(up):].split(down)[0]


def main():
    # Load all three canonical migrations before emitting any SQL.
    sql = [up_sql(filename) for filename in PARTNER_FILES]
    print(r"""\set ON_ERROR_STOP on
BEGIN;
LOCK TABLE goose_db_version IN EXCLUSIVE MODE;
DO $guard$
BEGIN
    IF (SELECT max(version_id) FROM goose_db_version) IS DISTINCT FROM 20
        OR (SELECT count(*) FROM goose_db_version WHERE version_id=20 AND is_applied) <> 1
        OR to_regclass('document_analysis_jobs') IS NULL
        OR to_regclass('document_analysis_sources') IS NULL
        OR to_regclass('current_document_analysis_jobs') IS NULL
        OR to_regclass('document_transmission_backfill') IS NULL
        OR NOT EXISTS (
            SELECT FROM pg_attribute WHERE attrelid='application_documents'::regclass
                AND attname='bank_transferred_sha256' AND NOT attisdropped
        )
        OR to_regclass('borrower_mandates') IS NOT NULL
        OR to_regclass('partner_applications') IS NOT NULL THEN
        RAISE EXCEPTION 'Expected the local document-analysis v20 database before partner migrations';
    END IF;
END;
$guard$;""")
    for migration in sql:
        print(migration)
    # Version 20 is now the canonical partner schema and version 23 was already applied.
    print("INSERT INTO goose_db_version(version_id,is_applied) VALUES (21,true),(22,true),(23,true);")
    print("COMMIT;")


if __name__ == "__main__":
    main()
