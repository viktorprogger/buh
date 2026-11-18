# Contextual purpose-year parsing

## Problem
The importer previously accepted the first standalone 20xx token in a payment purpose. Numeric fragments in identifiers could be mistaken for tax years and affect regular/advance classification.

## Decision and approach
Recognize a year only after the Serbian Latin or Cyrillic word `za/за`, followed by a four-digit 20xx value and a period. Require exactly one candidate; otherwise return no inferred year and preserve the importer's fallback behavior.

## Implemented
- Updated `internal/importer/importer.go` for context-aware extraction.
- Added `resolveSlipYear`: ordinary payments use the decision year; advances use their purpose year or the following year when the purpose year is ambiguous.
- Left the existing advance-classification algorithm unchanged.
- Added direct tests for Latin/Cyrillic formats, missing punctuation, missing context, multiple candidates, and fallback resolution.
- Updated importer PDF fixtures to use the tax-purpose format.

## Validation
`go test ./internal/importer -count=1` and `go test ./...` pass. `git diff --check` passes.

## Follow-up
The historical advance-slip year repair remains separate. Its migration must use the same contextual rule and still requires an approved collision-handling strategy.
