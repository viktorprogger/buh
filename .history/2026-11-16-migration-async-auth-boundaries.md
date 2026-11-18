# Constrained advance repair and async authentication boundaries

## Problem
Migration 048 could move every 2026 advance without checking the payment-purpose year, while protected async requests received login HTML through redirects. The importer also retained an unreachable fallback for ambiguous advances.

## Decision and approach
Use the same unambiguous contextual `za/за 20xx.` rule for migration 048, require the sole candidate to be 2027, and protect an owner when any 2027 advance already exists. Keep browser redirects, but return 401/403 for explicitly marked XHR and HTMX requests. On bulk-download 401, navigate to `/login`; do nothing special for 403. Remove the unreachable `decisionYear + 1` branch without changing advance classification.

## Implemented
- Synchronized the constrained migration in `db/migrations/048_repair_advance_slip_year.sql` and `cmd/server.go`.
- Added migration fixtures for Latin/Cyrillic candidates, 2026 purposes, malformed/multiple candidates, both ownership namespaces, owner protection, rollback, and idempotence.
- Added middleware coverage for browser redirects, async 401, async 403, and HTMX requests.
- Marked bulk-download fetches as XHR and redirected 401 responses to `/login`.
- Simplified `resolveSlipYear` and superseded the earlier ambiguous-fallback ADR.

## Validation
- `go test ./internal/middleware -run 'TestRequire(Accountant|Entrepreneur)' -count=1`
- `go test ./internal/importer -count=1`
- `docker compose exec -T app sh -c 'BUH_TEST_DATABASE_URL="$BUH_DATABASE_URL" go test ./...'` passed.
- PostgreSQL-backed migration and importer tests passed through the running PostgreSQL 16 compose service.
- The focused Playwright regressions for HTML responses, 401 navigation, and modal Close reachability passed.
- The complete `tests/bulk_slip_download.spec.ts` run had 4 passed and 7 environment-dependent failures: shared seeded data hid newly created accountant rows, and two ZIP assertions observed nondeterministic entry order. No failures were in the changed auth, HTML-response, or modal-close checks.
- Reference and embedded migration SQL matched exactly.

## Follow-up
Re-run the full browser file against a clean isolated database if its unrelated fixture assumptions need release-gate confirmation; no 2025-key migration is included.
