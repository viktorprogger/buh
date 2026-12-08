# Password change and role-owned personal navigation

## Problem
Accountants and entrepreneurs needed separate password settings without conflating credential management with business profiles, while preserving role-specific navigation and session behavior.

## Decision and approach
Use role-owned `/a/personal` and `/e/personal` GET/POST routes with shared validation: require the current password, require a new password of at least 8 characters, and require matching confirmation. Retain the existing bcrypt repositories and session; invalid input or current-password failure must neither report success nor update credentials. Record the boundary in ADR 026 and cover it with a Playwright contract.

## Implemented
Added the accountant and entrepreneur personal password settings routes, Serbian/English/Russian copy, accountant mobile native disclosure with primary links, language, and logout ordering, and the entrepreneur personal-settings sidebar entry. Added ADR 026 and `tests/personal_settings.spec.ts`.

## Validation
`go test ./...` passed; changed Go `gofmt -d` was clean; locale JSON parsed; `git diff --check` was clean. Focused Playwright browser acceptance against temporary `http://localhost:8082` passed all 10 tests, including credential changes/restoration, failure paths, session retention, role namespaces, and role-specific navigation. The temporary config was removed. Final screenshots were captured and visually inspected at `/tmp/buh-accountant-personal-desktop.png`, `/tmp/buh-accountant-personal-mobile.png`, and `/tmp/buh-entrepreneur-personal-mobile.png`.

## Follow-up
The repository's default Playwright port 8081 gate remains unavailable; the new authenticated forms use ordinary POSTs, and no CSRF strategy was established by this task/evidence. A separate project-wide CSRF design plus focused tests should be considered before security-complete treatment; no code follow-up is required for the approved scope.
