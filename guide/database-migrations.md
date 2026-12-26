# Database migrations

`memoryd --init-db` applies the schema versions bundled with that binary. It
records each version, name, SHA-256 checksum and application time in
`arkism.schema_migrations`. Readiness requires the complete, matching history.
The SQL assets live in `internal/memory/migrations/`; changing a recorded asset
blocks startup. Checksums use UTF-8 with LF line endings, including on Windows.

Version one freezes the previous initializer's schema, indexes, functions,
policies and triggers. An existing database without migration history runs that
idempotent baseline once. Records, approvals, the storage identity and an
existing paused recovery write gate survive. Later startups verify history and
apply only pending versions. Search-token backfill remains bounded and resumable
after the schema transaction commits; it is skipped while recovery writes are
paused.

Version two refreshes full-text indexes for descriptive memory conditions:
`memory_context.applicability`, `uncertainty` and `valid_from`. It adds a derived
index marker, a pending-row index and a GIN context-expression index without rewriting canonical records during
the schema transaction. The bounded backfill refreshes pre-context token vectors;
rows without descriptive context keep their existing vectors. New inserts and
replacements index the qualifiers immediately. Pending rows retain the existing
body index and use PostgreSQL's simple parser for context until normalized
backfill finishes; Korean particle matching on those qualifiers requires that
backfill. A paused recovery gate keeps backfill paused. Resume through the normal
recovery procedure, then rerun initialization to finish pending index work.
Approvals, source references, revisions and embeddings are unchanged.

Version six (`0006_named_entities`) adds a `metadata` column to
`arkism.entities` for names, types and aliases, and triggers that drop a
memory's name mentions when it is deleted, erased, quarantined or leaves
`active`. A name no other memory mentions is removed with a deleted, erased or
quarantined memory. Existing rows get empty metadata; no record is rewritten.

Version nine (`0009_maintenance_gate`) adds a persistent owner-only maintenance
operation and a transaction gate. With no operation, application access remains
open. An explicitly started operation blocks upgraded repository clients while
bounded privacy discovery or stale-dependency updates checkpoint their progress.
Restarting a process does not clear the operation. Older binaries and direct SQL
administrators bypass the application gate: stop old clients, upgrade remaining
clients and stop direct administrative writes before starting maintenance. Schema
history alone cannot establish that these prerequisites hold. See the
[operator CLI contract](work-records/2026-11-08-memory-maintenance-cli.md) for
status, revision checks, resume, hold and restricted cancellation. Initialization
refuses to proceed during active maintenance; use the matching maintenance CLI
to complete it first. Installing the migration does not start maintenance.

The Docker image holds that CLI. In the folder of the repository, this shows
whether a maintenance is active and how far it is:

```bash
docker compose -f deploy/docker/compose.yaml run --rm --no-deps api memory-maintenance status
```

It uses the connection of the schema owner. The two commands that begin a
maintenance also need the token of a person: add `--token-file
secrets/owner.token`. For a server installed by hand, build the CLI in a copy of
this repository of the same version with `go build ./cmd/memory-maintenance`, and
run it with `MEMORY_DATABASE_URL` set to the connection of `arkism_init`.

Version ten (`0010_job_queue_indexes`) adds three job indexes: ordered waiting
jobs by kind, ordered running jobs by kind, and update-order polling by kind.
The matching worker preserves `run_at ASC NULLS LAST,id` priority, expired-lease
recovery, token isolation and maintenance gating. No canonical job payload is
rewritten by this migration. The indexes are created in the ordinary migration
transaction, so job writes can wait during construction; the indexes also add
storage and write-maintenance cost. The existing general job index is retained.
See the [queue integration record](work-records/2026-11-08-memory-quality-queue-integration.md)
for the measured improvements and remaining workload-dependent limits.

Version twenty-three (`0023_oauth_client_eviction`) replaces the function that
registers an OAuth client. When the client table is full, the oldest clients
nobody approved make room instead of refusing the new one. Approved clients,
their grants and clients with a code still to redeem are kept. No row is
rewritten by the migration itself.

Version twenty-four (`0024_oauth_skill_actions`) adds two actions to the fixed sets of connected
assistants (OAuth grants): `read:skill_evidence` for every grant and `write:agent_runs` for read-write
ones. A person whose permissions are listed one by one, and who could approve a connection before, gets
the new actions of that access during the upgrade, so approving still works. Live grants get them too when
the person who approved the connection holds the action in that space; nobody has to connect again. A row
that denies an action stays. A list written from now on must name both actions to approve read-write
connections. A database with a paused recovery write gate and such a person or grant fails the upgrade
until writes are resumed, as with version twenty.

Version twenty-five (`0025_blob_reference_count`) adds one function that counts every attachment of a
stored file, also those of other people, for the check that guards the file. Before it a file that two
people kept could be neither opened nor kept again. No row is rewritten.

Version twenty-six (`0026_space_grants`) adds functions that let a person who administers a space copy
or rename it to a project name nobody uses, with the grants that belong to it. Only the schema owner can
write grants otherwise, so both were refused on every install. An import can ask which of the people in a
bundle have no access to the space, and a deletion can ask whether a copy from or to the space is still
running. The name of a deleted space can be taken again; its old decision counts go then. Deleting or
renaming a space now also deletes its unredeemed OAuth codes. No row is rewritten.

Version twenty-seven (`0027_decision_counting`) lets one audit row stand for several decisions, so that
clearing a space writes one row with the number of memories instead of one row for each. It replaces one
function: no table is read, locked or rewritten, whatever its size. The day it was applied is also the day
from which `GET /v1/decisions/summary` holds every change to a saved memory and every skill approval
(`detailed_since`); the counts of earlier days stay as they are.

Version twenty-eight (`0028_oauth_shared_approval`) adds one function. It tells a signed-in person whether
somebody else on the server may allow connections too, so that the app then asks for the number of the
connection page. No row is read or changed by the migration.

## Upgrade

1. Keep a tested backup and its matching binary. Stop the API, worker, timers and
   desktop processes that use the database. Review the target version's changes.
2. Use a direct database connection as `arkism_init` or the database/schema owner
   with the DDL privileges described in [server.md](server.md). Extension setup
   still requires the privileges specified there. Use the **new** binary with
   `memoryd --init-db`; never give the application account migration privileges.
3. Run `memoryd --check-indexes` using the application connection, then start the
   matching API and worker. The built-in desktop runtime performs initialization
   with its separate initializer connection before starting the application.

Concurrent initializers serialize through a database-local, transaction-scoped
advisory lock. Lock waits are limited to five seconds; the whole schema operation
is limited to two minutes and also respects the caller's earlier deadline. A
timeout or statement failure rolls back **all** pending DDL and history rows in
that attempt. Resolve the cause and retry with the same binary. The tool reports
the failed phase/version and a safe SQLSTATE code for failed migration statements
or lock acquisition, without printing SQL, database credentials or data.

Application sessions may read history but cannot insert, update, delete or
truncate it. Missing entries, altered checksums/names, gaps and unknown newer
versions fail readiness and initialization. An empty existing history table is
an error. Do not repair these errors by deleting rows or rewriting checksums.
The migration owner is trusted and can alter the database; this ledger does not
protect against a malicious database administrator.

## Restore and rollback

Follow [backup-restore.md](backup-restore.md): restore the dump into a new empty
database **before** running initialization. A versioned dump carries its migration
history. After restoration, initialize it with a matching or newer compatible
binary, then check indexes. An older unversioned dump is adopted through the
baseline. Initialization preserves the recovery write pause; it does not approve
restored data, replay later deletions, adopt files or reopen writers.

There are no automatic down migrations. Restore the tested pre-upgrade backup
into another empty database and use its matching binary for rollback. Binaries
that predate migration tracking cannot retroactively enforce the new history
contract; do not point them at an upgraded database.

## Add a migration

Add a numbered SQL asset, embed it, and append its consecutive version/name to
`schemaMigrations()`. Keep all previously applied assets unchanged. Every batch
runs in the outer PostgreSQL transaction: do not add transaction control,
`CREATE INDEX CONCURRENTLY`, external commands or operations that require leaving
that transaction. A long or destructive upgrade needs an explicit staged design
and backup/restore rehearsal before it ships.

Regression tests use disposable loopback databases: empty bootstrap, an
independent unversioned fixture, no replay, data/pause preservation, concurrent
initialization, cancelled lock/retry, partial-failure rollback, incompatible
history and application privileges. The authenticated backup roundtrip also
restores the history and verifies readiness before applying recovery actions.
These tests do not constitute an upgrade of a user's installed database.

The SQL dialect is PostgreSQL/PLpgSQL. Sonar's Oracle PL/SQL analyzer is mapped
to Oracle-specific suffixes, rather than its default `.sql` mapping; see
[Sonar's language-mapping documentation](https://docs.sonarsource.com/sonarqube-server/analyzing-source-code/languages/t-sql).
PostgreSQL executes the migration, function, RLS and privilege regression tests;
the Go, JavaScript, Python and other configured Sonar analyses still run.

PostgreSQL documents [transaction-scoped advisory locks](https://www.postgresql.org/docs/18/explicit-locking.html#ADVISORY-LOCKS)
and [object privileges](https://www.postgresql.org/docs/18/ddl-priv.html).

Version eight (`0008_search_tokens_nfc`) marks existing token vectors as version
one and fresh writes as version two. The pending-version index drives a bounded,
resumable NFC backfill; canonical payloads, approvals and revisions are unchanged.
Until backfill finishes, old decomposed tokens may still differ from normalized
queries. A paused recovery write gate keeps this backfill paused.
