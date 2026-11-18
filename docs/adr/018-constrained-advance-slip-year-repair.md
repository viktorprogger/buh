# Constrained advance-slip year repair

## Context

Migration 048 repairs advance slip records that were stored under 2026 even though the payment purpose identifies 2027. Moving every 2026 advance is unsafe: regular or ambiguous purposes can be misclassified, and an owner may already have a 2027 advance. Migration 048 has not been applied in production, so its two SQL copies can be corrected before release.

## Alternatives considered

1. **Move every 2026 advance without inspecting `purpose`.** This is simple but can change valid 2026 records.
2. **Create a follow-up migration.** This would be required if migration 048 had already run, but would leave the unapplied migration with an unsafe definition and duplicate the repair path.
3. **Constrain migration 048 in place.** Match exactly one contextual `za/за 20xx.` candidate, require that candidate to be `2027.`, and exclude owners with any 2027 advance.

## Chosen option

Use the third option in both the reference SQL and the embedded `cmd/server.go` SQL. Each ownership namespace is updated separately with these predicates:

- `advance = TRUE` and `year = 2026`;
- exactly one contextual `za/за 20xx.` match;
- exactly one contextual `za/за 2027.` match;
- no advance for the same owner at year 2027.

The existing `app_updates` insertion remains unchanged and the update is naturally idempotent after the year changes.

## Consequences

- Valid Latin and Cyrillic 2027 advance purposes are repaired for managed and standalone owners.
- 2026 purposes, malformed purposes, and multiple candidates remain unchanged.
- Owners with an existing 2027 advance are protected as a unit.
- The reference migration and embedded migration must remain synchronized.
