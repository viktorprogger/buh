# Remove the ambiguous advance-year fallback

## Context

Purpose-year extraction now returns no year for missing, malformed, or multiple contextual candidates. The importer already determines `advance` only when a newer recognized purpose year is present, so an `advance` row with `purposeYear == 0` cannot be produced by the classification algorithm.

## Alternatives considered

1. **Keep assigning `decisionYear + 1` to an ambiguous advance.** This preserves the old branch but relies on a state the current classifier cannot produce and could hide future classification mistakes.
2. **Add a new heuristic to classify ambiguous payments as advances.** This expands importer behavior beyond the requested fix and risks changing ordinary payments.
3. **Remove the unreachable branch and preserve the existing classifier.** This keeps ordinary rows on `decisionYear` and recognized advances on their purpose year.

## Chosen option

Use a minimal `resolveSlipYear` rule: recognized advances use `purposeYear`; all other rows use `decisionYear`. Do not change advance classification or add a new ambiguous-payment category.

## Consequences

- The unreachable `decisionYear + 1` behavior is gone.
- Ambiguous purposes do not gain a new advance classification.
- Existing regular and recognized mixed-year imports retain their grouping behavior.
