# Complete bounded accountant-copy diagnostics

## Problem
Operators could see only the first invalid PIB or preflight business error, requiring repeated dry-runs. Collecting findings must not approve a partial plan, permit subset copying, or continue querying an aborted PostgreSQL transaction.

## Decision and approach
ADR 025 chooses contextual joined errors through existing signatures instead of fail-fast validation or a new public diagnostics API. Retain valid first-occurrence input candidates, collect independently evaluable findings in stable order, and block the entire copy on any error. Hard input bounds and fatal infrastructure errors stop validation explicitly while preserving earlier findings and native causes. ADR 024's migration/business separation remains unchanged.

## Implemented
Aggregated invalid/duplicate input, source/target conflicts, selected-row ownership/state, and history-actor diagnostics. The CLI combines input and read-only preflight errors before any plan approval or write transaction. Fatal startup/transaction/query errors preserve accumulated diagnostics and stop dependent work. The parser retains at most 200 candidates, and over-limit direct requests are rejected before database access. Public shapes, successful reports, and the atomic apply algorithm are unchanged.

## Validation
Fresh independent re-verification accepted the final changes. Focused PostgreSQL tests passed with 79 passing events including subtests, no failures, and no skips; targeted `go vet`, formatting, and diff checks passed. The preceding independent broad review and race run each passed 67 events without failures or skips; race was not repeated after the final input-classification and wording changes. Independently authored behavioral red tests preceded production changes and repairs. The initial independent full-suite run had 159 passing events, one unchanged failure at `migration_advance_slip_year_test.go:114`, and no skips; the full suite was not rerun after repairs and is not claimed green.

## Follow-up
Production schema/data and a dedicated concurrent-Apply scenario remain unverified. The unrelated migration-test failure, pre-existing formatting findings, and oversized history index remain recorded in `.pi/plans/2026-11-30-accountant-pausal-copy/implementation-issues.md`; none is repaired by this task.
