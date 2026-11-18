# Contextual purpose-year parsing

## Context

Imported payment purposes can contain unrelated numeric values, including four-digit fragments inside identifiers. Extracting the first 20xx token can therefore assign a false tax year. Tax-authority purposes observed in the decision data express the tax year as `za 2027.`, `za 2027. godinu`, or the equivalent Serbian Cyrillic `за 2027.` form.

## Alternatives considered

1. **Keep the generic first-20xx parser.** This preserves maximum permissiveness but can interpret identifier fragments as tax years.
2. **Parse every four-digit value and select by position or range.** This remains dependent on undocumented text layout and is unsafe when purposes contain multiple numeric fields.
3. **Require one contextual `za/за 20xx.` occurrence.** This rejects unrelated numbers and leaves ambiguous purposes without an inferred year.

## Chosen option

Use the third option. `extractPurposeYear` accepts exactly one year written after `za` or `за` and followed by a period. It returns no year when the context is missing or more than one candidate is present.

## Consequences

- Known Latin and Cyrillic tax-purpose formats continue to classify regular and advance slips.
- Identifier fragments and incomplete year text no longer influence import classification.
- Purposes without one unambiguous contextual year retain the existing fallback behavior.
- The historical data migration remains a separate operation and must apply the same contextual rule before changing stored years.
