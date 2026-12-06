# ADR 021: Accountant pausal copy scope and field policy

## Context

The application stores accountant-managed pausal profiles separately from entrepreneur-user-owned data. The operator needs to copy selected managed data from one existing accountant to another by PIB while leaving the source unchanged and without transferring the existing pairing.

The copy must preserve historical accounting data, but pairing state and merge markers describe the relationship with the original entrepreneur user rather than the new accountant-owned copy.

## Alternatives considered

1. Copy the approved managed graph and preserve historical fields.
   - Copy the managed profile, managed-owned slips, managed KPO books, KPO entries, and slip history.
   - Generate new IDs and remap parent references.
   - Preserve timestamps and business fields.
   - Clear pairing fields and do not copy pairing or merge state.
2. Copy only current profile and accounting rows, omitting history.
   - Simpler and avoids actor remapping.
   - Loses the audit timeline and makes the target less faithful to the source.
3. Copy all related rows including pairing and merge markers.
   - Appears complete.
   - Would attach the target to entrepreneur-user state owned by the source relationship and could falsely show KPO/slip merges.

## Decision

Choose alternative 1.

Copy:

- managed_entrepreneurs profile fields owned by the accountant;
- managed-owned slip_records;
- managed-owned kpo_books;
- their kpo_entries;
- slip_history rows for copied slips.

For history, remap slip_id to the new slip and map accountant actors from the source accountant ID to the target accountant ID. Preserve other actor IDs because the entrepreneur user remains associated with the original accountant relationship. Preserve all approved timestamps and JSON/event fields.

Do not copy entrepreneur_user_id, paired_at, invitations, entrepreneur-user-owned slips or KPO books, clients, invoices, bank accounts, upload data, slip_merges, or other user-owned data. Set target managed KPO merged_at to NULL. A non-NULL merged_at on a source managed book is unsupported source state and aborts the operation.

## Consequences

- The target receives an unpaired accountant-owned copy.
- The source pairing and source user data remain unchanged.
- The target receives an audit timeline, but non-accountant history actors may still refer to the original entrepreneur user.
- The target does not inherit pairing merge status; any later pairing is a separate manual process.
- The copy remains intentionally schema-specific and does not attempt automatic merging.
