# ADR 024: Accountant copy migration boundary

## Context

The accountant paušal copy is a data operation, while application deployment owns schema migrations. Runtime schema inspection would make copy code intersect with migration concerns and would duplicate deployment/test responsibility. The copy must therefore operate against the schema it assumes, using ordinary SQL and PostgreSQL's native integrity and transaction behavior.

## Alternatives considered

1. **Retain runtime introspection.** Inspect `schema_migrations` or PostgreSQL catalogs, reconstruct or parse `CHECK` SQL, and verify tables, columns, indexes, or constraints before copying. This adds migration/schema coupling, duplicates deployment knowledge, and can drift from the actual application migration process.
2. **Rely on migrations, deployment, tests, and normal SQL.** Deployment applies migrations; tests exercise the supported schema; copy SQL assumes that schema and validates only request and selected-row business integrity. SQL failures retain their underlying database cause and roll back the transaction.

## Decision

Choose alternative 2. Migrations and accountant-copy business code must not intersect. Copy code must not inspect `schema_migrations` or PostgreSQL catalogs, reconstruct or parse `CHECK` SQL, or verify tables, columns, indexes, or constraints at runtime. Application deployment and migrations own schema correctness.

The copy still performs all approved input, ownership, source/target, pairing, ID/timestamp, history, exclusion, lock, and transaction checks. It uses normal SQL and relies on PostgreSQL constraints and transactions for database integrity. Any SQL failure surfaces with its underlying cause and rolls back the complete operation.

This ADR supersedes the runtime-inspection portion of [ADR 023](023-accountant-pausal-copy-schema-policy.md). ADR 023 remains historical and its no-DDL/no-`runMigrations` decision is retained.

## Consequences

- No copy-specific schema gate or catalog query is part of the operation.
- Deployment and migration authors must make the assumed schema available before copying; tests cover the supported contract.
- A missing or incompatible schema appears as the underlying SQL failure during normal reads/writes and cannot cause a partial committed copy.
- This decision introduces no migration, schema storage, generalized migration tooling, or compatibility guarantee.
