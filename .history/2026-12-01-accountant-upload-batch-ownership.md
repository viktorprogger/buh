# Accountant Upload Batch Ownership

## Problem
The accountant upload batch status endpoint allowed any authenticated accountant who knew a batch UUID to view filenames, entrepreneur names, and slip counts.

## Decision and approach
Enforce owner matching in `uploadqueue.Repo.BatchSummary` using the authenticated accountant ID passed by `handleBatchStatus`. Repository-level enforcement was chosen over a handler-only ownership query so future callers cannot bypass the data-access invariant. Missing and foreign batches use the existing 404 path.

## Implemented
The batch status lookup now scopes summary data to the authenticated accountant. Upload flow and deadline behavior remain unchanged.

## Validation
Passed focused regression, `go test ./internal/web/accountant`, `go test ./...`, `go vet ./...`, and `git diff --check`. Live PostgreSQL, browser, and deployment validation were not run.

## Follow-up
None.
