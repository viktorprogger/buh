# Ambiguous purpose-year fallback

> **Status:** Superseded by [ADR 020](020-remove-ambiguous-advance-fallback.md). The fallback described here was removed once contextual purpose-year classification made the ambiguous-advance state unreachable.

## Context

`extractPurposeYear` deliberately returns no year for missing, malformed, or multiple `za/за 20xx.` candidates. Import storage still requires a deterministic year. Advance classification is already defined by the importer and must not be changed as part of this fallback.

## Alternatives considered

1. **Store no year for ambiguous purposes.** This preserves the ambiguity but loses the grouping year required by the slip record.
2. **Assign the next year to every ambiguous purpose.** This can incorrectly move ordinary payments into the advance year.
3. **Resolve the year from the existing advance classification.** Ordinary payments use the decision year; advances use their recognized purpose year, or the year immediately after the decision year when their purpose year is ambiguous.

## Chosen option

Use the third option through `resolveSlipYear`. If the payment is ordinary, return `decisionYear`. If it is an advance, return the extracted purpose year when available; otherwise return `decisionYear + 1`. If no decision year exists, return 0.

## Consequences

- The existing advance-classification algorithm remains unchanged.
- Ambiguous ordinary payments remain grouped with the decision year.
- Ambiguous advances receive the deterministic following-year fallback.
- Historical stored records are not repaired by this runtime rule; that remains a separate migration decision.
