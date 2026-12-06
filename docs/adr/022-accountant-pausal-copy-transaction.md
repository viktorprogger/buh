# ADR 022: Accountant pausal copy transaction boundary

## Context

The copy spans a managed profile, payment slips, KPO books, KPO entries, and slip history. A validation or insert failure for any one PIB must prevent partial writes for the entire input file. Existing repositories own sql.DB, contain permissive copy/upsert behavior, and cannot be composed into one caller-owned transaction.

## Alternatives considered

1. Dedicated copy SQL on one caller-owned transaction.
   - Preflight uses read-only SQL.
   - Apply uses one explicit sql.Tx for the complete PIB list.
   - The copy service controls ID maps, target-conflict rejection, field exclusions, history remapping, and rollback.
2. Refactor all relevant repositories to accept a transaction-aware DB interface.
   - Could increase reuse.
   - Requires coordinated changes across several repositories and still needs new strict copy methods and exclusion rules.
   - Risks changing existing repository behavior for unrelated features.
3. Reuse existing copy helpers.
   - Minimal code.
   - Existing helpers are for pairing/unpairing, use permissive conflict behavior, omit required fields, and do not guarantee the approved atomic boundary.

## Decision

Choose alternative 1.

The new copy service uses narrow, explicit SQL for the current active schema. It performs complete preflight before writing, then inserts in graph order inside one transaction:

1. managed profile;
2. managed slips;
3. managed KPO books;
4. KPO entries;
5. remapped slip history.

Every copied row receives a new generated ID. Source-profile and source-book/slip maps are kept in memory for the bounded maximum of 200 PIBs. The operation commits only after all rows and report data succeed; any error rolls back the whole input.

Use serializable isolation or an equivalent explicit key/locking strategy so two copies targeting the same source/target PIB cannot both pass the absence check and commit. A serialization/deadlock failure is reported as a rollback/retryable error, not silently retried or merged.

## Consequences

- SQL is intentionally coupled to the active application schema.
- Existing repositories remain unchanged.
- The operation has a small, auditable transaction boundary and can enforce stricter semantics than existing pairing helpers.
- Future schema changes must update this operation deliberately and be covered by tests.
- The command is synchronous and has no partial/resumable mode.
