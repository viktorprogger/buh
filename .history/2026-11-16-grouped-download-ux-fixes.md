# Grouped download response and modal usability fixes

## Problem
The accountant grouped-download UI treated any successful HTTP response as a ZIP download, so an HTML login page could be downloaded as `uplatnice.zip`. Long result lists could also place the modal close action outside the viewport.

## Decision and approach
Keep the existing authentication behavior and validate the download contract in the browser: successful downloads must advertise `application/zip`; JSON result responses retain their existing missing/error handling. Make the fixed modal overlay vertically scrollable instead of reducing the result list or changing the modal structure.

## Implemented
- `internal/web/static/accountant-list.js` rejects successful non-JSON responses whose content type is not `application/zip`.
- `internal/web/templates/index.html` adds vertical scrolling to the fixed grouped-download modal.
- Focused Playwright coverage verifies both the HTML-login negative path and closing a modal after selecting ten rows.

## Validation
The two focused Playwright tests pass. `go test ./...` and `git diff --check` pass. The full grouped-download Playwright file still has unrelated existing failures in ZIP entry ordering and assumptions about which paginated rows contain newly created entrepreneurs; the two new regression tests pass independently.

## Follow-up
The production advance-slip year repair remains intentionally deferred to a separate discussion and is recorded in `implementation-issues.md`.
