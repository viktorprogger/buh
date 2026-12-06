# ADR 025: Complete bounded accountant-copy diagnostics

## Context

The operator needs all recoverable PIB-file and preflight business-validation errors in one invocation instead of repeatedly correcting the first error. Diagnostics must not weaken the existing no-write-on-error and complete-list transaction guarantees. ADR 024's migration/business boundary remains unchanged.

## Alternatives considered

1. Keep fail-fast validation. This is simple but hides later input and business errors and requires repeated production dry-runs.
2. Collect contextual errors through the existing return signatures with joined errors. Preserve valid input candidates for read-only checks, collect independent business findings, and reject the entire operation when any error exists.
3. Add a new public diagnostics/result model and renderer. This could provide structured machine-readable fields but is unnecessary for the requested operator error listing and would expand the API.

## Decision

Choose alternative 2. Preserve the public service/parser signatures and existing error identities through `errors.Is` and `errors.As`; use contextual joined errors rather than introducing a general validation framework.

- Parse the bounded file in line order. Invalid and duplicate PIBs are recoverable findings with line/value context; retain only valid first-occurrence candidates in their original order. `ParsePIBs` and `LoadRequest` may return those candidates together with a non-nil diagnostic error.
- The CLI may pass retained candidates to read-only preflight despite recoverable input findings. It must combine input and preflight errors and return failure before printing an approved plan or beginning a write transaction if any finding exists. Do not add a misleading empty-input error when invalid input already explains the absence of valid candidates.
- Preflight checks all valid requested PIBs and all independently evaluable source/target/selected-row business conditions, with contextual findings in stable request/check/row order. A missing source does not suppress an independently detectable target conflict. Invalid ownership, merged books, entry state, and history actors must not hide other evaluable selected-row issues.
- If preflight finds any errors, it returns no approved or partial usable plan. Successful plan/report rendering and the apply algorithm stay unchanged. Real apply is never permitted for a subset after diagnostic errors.
- Invalid/duplicate PIBs supplied directly to preflight are also collected without preventing other valid candidates from being checked.
- Preserve existing 200-PIB, 128-byte-line, and 32-KiB-file limits as hard safety boundaries. File IO, native SQL, connection or cancellation failures also stop work that cannot safely continue. Preserve previously collected findings and the underlying fatal cause; explicitly state that validation stopped or is incomplete rather than claiming all checks completed.
- Without both accountant identities, per-PIB checks cannot be completed. Report independently discoverable account lookup errors, then stop dependent checks.
- Never attempt to continue an aborted PostgreSQL transaction or add savepoint recovery. No schema/catalog/migration inspection, migration execution, DDL, new dependencies, partial-copy mode, or unrelated cleanup is introduced.

## Consequences

A dry-run with validation errors exits nonzero and lists the recoverable findings instead of approving a plan. Correcting those findings still requires a clean preflight before any writes. Input bounds and infrastructure failures remain explicit limits on diagnostic completeness; unchanged transaction, ownership, graph, history, and source-immutability tests continue to protect apply safety.
