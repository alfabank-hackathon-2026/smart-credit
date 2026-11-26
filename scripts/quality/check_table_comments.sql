DO $check$
DECLARE
    missing text;
BEGIN
    SELECT string_agg(c.relname, ', ' ORDER BY c.relname) INTO missing
    FROM pg_class AS c
    JOIN pg_namespace AS n ON n.oid = c.relnamespace
    WHERE n.nspname = 'public'
      AND c.relkind IN ('r', 'p')
      AND c.relname <> 'goose_db_version'
      AND COALESCE(btrim(obj_description(c.oid, 'pg_class')), '') = '';

    IF missing IS NOT NULL THEN
        RAISE EXCEPTION 'Missing table comments in %: %', current_database(), missing;
    END IF;
END
$check$;
