# PostgreSQL store: one-time setup

Run as a database administrator. Names are examples; the schema name must be lower-case letters, digits and underscores.

```sql
CREATE ROLE memory_owner LOGIN;   -- used only by memorypack to publish a generation
CREATE ROLE memory_reader LOGIN;  -- used by memoryd; can read, nothing else
CREATE SCHEMA memory AUTHORIZATION memory_owner;
GRANT USAGE ON SCHEMA memory TO memory_reader;
ALTER DEFAULT PRIVILEGES FOR ROLE memory_owner IN SCHEMA memory GRANT SELECT ON TABLES TO memory_reader;
```

Passwords are set by the administrator and kept in `~/.pgpass` (mode 0600) or the `PGPASSWORD` environment of the service account. They are never passed as a flag and never written to a log. The tools read the standard `PGHOST`, `PGPORT`, `PGDATABASE`, `PGUSER` and `PGSSLMODE` variables.

Publish a generation (replaces the stored one in a single transaction):

    PGUSER=memory_owner memorypack -items items.jsonl -vectors v.f32 -dim 768 -embedder NAME -generation ID -pg-schema memory

Serve it (read-only session, read-only role):

    PGUSER=memory_reader memoryd -pg-schema memory

Tests: set `MEMORY_PG_TEST_OWNER` and `MEMORY_PG_TEST_READER` to connection strings for two such roles on a throwaway database with a schema `memory_test`; without them the database tests are skipped.
