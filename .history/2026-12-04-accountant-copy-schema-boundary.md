# Accountant copy migration boundary

## Problem

The approved accountant paušal copy contract needed to remove runtime database-schema inspection without weakening the copy graph's business and transaction safeguards.

## Decision and approach

Rely on application deployment, migrations, tests, normal SQL, and native PostgreSQL constraints/transactions. Copy code must not inspect `schema_migrations` or PostgreSQL catalogs, reconstruct or parse `CHECK` SQL, or verify tables, columns, indexes, or constraints. Preserve the no-DDL/no-`runMigrations` boundary. ADR 024 records the decision and supersedes ADR 023's runtime-inspection portion while retaining its no-DDL decision.

## Implemented

Removed the runtime schema gate, migration/catalog queries, constraint/index inspection helpers, and synthetic schema-error classification from accountant-copy code. Native SQL errors now retain their underlying cause. Updated isolated fixtures and behavioral tests for migration-state independence, native query errors, and transactional constraint failure. Reconciled the documentation and plan gates; the approved copy graph, ownership checks, IDs/timestamps, source immutability, locks, transactions, reporting, and exclusions remain unchanged.

## Validation

Independent verification on disposable PostgreSQL 16 passed the focused `internal/accountantcopy` and `cmd` tests and their race run: 43 passing test events each, no failures or skips. Targeted static checks, formatting, and diff whitespace checks passed; source inspection found no runtime schema-inspection mechanism remaining. Full `go test ./...` reported 152 passing events and one unrelated failure at `migration_advance_slip_year_test.go:114`; see the task's `implementation-issues.md`. Production data/schema and a dedicated concurrent-Apply integration scenario were not inspected. A stale architecture acceptance sentence was corrected after review; no production changes followed verification.

## Follow-up

Handle the unrelated full-suite migration-test failure, oversized history index, and pre-existing formatting findings separately, as recorded in `.pi/plans/2026-11-30-accountant-pausal-copy/implementation-issues.md`. Deployment and migration authors remain responsible for supplying the schema assumed by ordinary copy SQL.
