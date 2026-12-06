# Accountant paušal graph-copy CLI

## Problem
Accountants need a fail-closed operator command to copy selected accountant-managed pausal data by PIB between existing accountant accounts without deleting or mutating the source graph. The operation must avoid partial commits and must not silently copy entrepreneur-owned or paired state.

## Decision and approach
Use a schema-specific Cobra command with a read-only preflight plan and a caller-owned SERIALIZABLE PostgreSQL transaction. Resolve exact accountant emails and accountant-scoped PIBs, validate ownership/state/schema contracts before writes, generate fresh IDs and explicit parent maps, preserve approved fields/timestamps/history, clear target pairing, omit entrepreneur-owned data and merges, and reject stale/conflicting plans. The command requires the active executable migration marker 048_repair_advance_slip_year and performs no migrations or DDL. Alternatives of moving/deleting source data, repository-wide transaction refactoring, and migration-running behavior were rejected to preserve source integrity and operational safety.

## Implemented
Added input parsing and deterministic plan/report contracts; preflight validation and fingerprints; transactional profile/slip/KPO/history copying with source-accountant actor remapping and validated entrepreneur-actor preservation; dry-run and Cobra transaction wiring; stale-plan/conflict/rollback protections; and focused tests including schema-marker and invalid-history-actor gates. Entrepreneur history actors require a non-null paired_at and matching entrepreneur_user_id.

## Validation
Docker PostgreSQL-backed `cmd` and `internal/accountantcopy` tests passed, along with `gofmt`, `go vet`, and `git diff --check`. The real 60-PIB read-only dry-run passed with profiles=60, slips=110, books=84, entries=126, history=255, omitted-merges=6. The live Docker copy committed successfully in 1.090765834 seconds with the same counts. Source pre/post fingerprints and counts were unchanged; target semantic graph fidelity matched, target IDs were fresh, pairing and entrepreneur ownership were cleared/omitted, six source merge markers were omitted, and source entrepreneur-owned omission rows remained 15 each. The PostgreSQL READ ONLY/FOR SHARE issue was fixed with separate no-lock Preflight and locking Apply modes, preserving ADR 022.

## Follow-up
Benchmark data intentionally remains in the Docker test database for repeat verification. No cleanup or commit was performed; production verification remains outstanding.
