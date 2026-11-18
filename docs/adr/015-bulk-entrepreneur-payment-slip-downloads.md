# Bulk entrepreneur payment-slip downloads

## Context

The accountant entrepreneurs list needs two grouped actions: download current-year current payment slips and current-year advance payment slips. The required result is one ZIP per selected entrepreneur, with the same PDF/ZIP contents as the existing individual flow. Missing slips for one entrepreneur must not prevent successful downloads for others, and the UI must show a status and file count for every selected entrepreneur.

The existing browser download endpoint returns one ZIP response, and the list currently has HTMX pagination without cross-page selection state.

## Alternatives considered

### One combined ZIP response

The server could return one archive containing one nested ZIP per entrepreneur. This is simple and reliable for browsers, but produces one downloaded file rather than one ZIP per entrepreneur and changes the requested result.

### One multipart response

The server could return `multipart/mixed` with several ZIP parts. Normal browsers do not save each part as a separate download; client code would still need to parse the response and create multiple downloads. It adds parsing and error-handling complexity without removing the browser's multiple-download behavior.

### Independent per-entrepreneur requests

The list could start one same-origin request for each selected entrepreneur. Each request returns one ZIP or one machine-readable missing/error result. This supports independent partial success, preserves the existing archive generator, and lets the browser handle each ZIP as a normal download.

## Decision

Use independent same-origin requests started in parallel by one user action. The server authorizes every entrepreneur against the accountant session, filters slips by current year and `Advance` (`false` for current, `true` for advance), and reuses the existing PDF/ZIP generation helpers. The client displays one modal row per selected entrepreneur and updates each row as its request settles.

Selection is limited to the currently rendered list page. HTMX pagination replaces the list fragment and clears selection; cross-page selection is not introduced without a separate selection-state contract.

A missing paushal name links to its entrepreneur card. A separate localized action links to the existing general accountant upload flow for decisions from the tax authority.

## Why

This preserves the exact separate-ZIP outcome while keeping existing individual download behavior unchanged. Independent requests make partial failures explicit and prevent one missing entrepreneur from cancelling other downloads. Parallel initiation matches the expected one-click multi-download experience; the browser may still apply its normal permission policy for multiple downloads.

## Consequences

- The browser receives multiple normal ZIP downloads rather than one combined file.
- The server needs a new per-entrepreneur grouped-download operation and machine-readable missing/error responses.
- The list needs new selection, modal/progress, and localized status/count UI.
- The implementation must preserve authorization and existing archive regression coverage.
- Cross-page selections are intentionally not retained.
