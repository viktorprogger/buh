# ADR 023: Accountant pausal copy schema and migration policy

> **Superseded notice:** ADR 024 supersedes this ADR's runtime schema-inspection portion. Its no-DDL and no-`runMigrations` decision remains historical and retained. See [ADR 024](024-accountant-copy-migration-boundary.md).

## Context

The application keeps executable migrations hardcoded in cmd/server.go, and the server applies pending migrations at startup. The copy command is an operator data operation against a production database. Running unrelated pending DDL as a side effect of a data-copy command would increase operational risk and could race with the running server.

## Alternatives considered

1. Require the database to already have the current compatible schema.
   - The command verifies the required schema contract and fails closed if it is missing or incompatible.
   - The command performs no DDL and does not call runMigrations.
2. Run the application's migration runner before copying.
   - Convenient for a fresh database.
   - May mutate production schema unexpectedly, races with server startup, and couples the copy operation to migration internals.
3. Introduce a standalone universal migration framework.
   - Could separate migration execution from the server.
   - Is outside the approved scope and disproportionate to one schema-specific operator operation.

## Decision

Choose alternative 1.

The command requires the current compatible schema and performs no migrations. It checks the required table, column, constraint, and index contract before any copy writes. Missing or incompatible schema is a preflight error with zero data mutations.

If a future application change requires a schema migration for this operation, that migration must be reviewed and added through the existing application migration process in both executable and reference locations. It must not be hidden in the copy command.

## Consequences

- Operators must migrate the application normally before running the copy.
- A stale database fails safely instead of being modified unexpectedly.
- The command remains a data-copy tool rather than a second migration runner.
- Schema drift and out-of-band constraints remain an operational prerequisite to verify before a production run.
