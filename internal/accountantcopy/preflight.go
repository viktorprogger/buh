package accountantcopy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"buh/internal/validate"

	"github.com/google/uuid"
)

// preflightStoppedError distinguishes terminal failures from recoverable business
// findings, including when both are joined for the same PIB.
type preflightStoppedError struct {
	cause error
}

func (e *preflightStoppedError) Error() string {
	return "validation stopped/incomplete: " + e.cause.Error()
}

func (e *preflightStoppedError) Unwrap() error { return e.cause }

func stopPreflight(err error) error { return &preflightStoppedError{cause: err} }

func preflightStopped(err error) bool {
	var stopped *preflightStoppedError
	return errors.As(err, &stopped)
}

// Preflight deliberately uses only read-only SQL. It does not use the normal
// repositories: their upsert methods are intentionally permissive for this
// operation.
func (s *Service) Preflight(ctx context.Context, req Request) (Plan, error) {
	if len(req.PIBs) == 0 {
		return Plan{}, ErrEmptyInput
	}
	var findings []error
	pibs := req.PIBs
	if len(pibs) > MaxPIBs {
		pibs = pibs[:MaxPIBs]
	}
	seen := make(map[string]struct{}, len(pibs))
	validPIBs := make([]string, 0, len(pibs))
	for i, pib := range pibs {
		if !validate.PIB(pib) {
			findings = append(findings, fmt.Errorf("request PIB %d (%q): %w", i+1, pib, ErrInvalidPIB))
			continue
		}
		if _, ok := seen[pib]; ok {
			findings = append(findings, fmt.Errorf("request PIB %d (%q): %w", i+1, pib, ErrDuplicatePIB))
			continue
		}
		seen[pib] = struct{}{}
		validPIBs = append(validPIBs, pib)
	}
	if len(req.PIBs) > MaxPIBs {
		findings = append(findings, fmt.Errorf("%w: limit is %d; validation stopped/incomplete", ErrTooManyPIBs, MaxPIBs))
		return Plan{}, errors.Join(findings...)
	}
	if len(validPIBs) == 0 {
		if len(findings) == 0 {
			findings = append(findings, ErrEmptyInput)
		}
		return Plan{}, errors.Join(findings...)
	}
	if req.From == "" || req.To == "" {
		findings = append(findings, ErrInvalidRequest)
		return Plan{}, errors.Join(findings...)
	}
	if req.From == req.To {
		findings = append(findings, ErrIdenticalAccounts)
		return Plan{}, errors.Join(findings...)
	}
	if s == nil || s.db == nil {
		findings = append(findings, stopPreflight(fmt.Errorf("%w: database is nil", ErrInvalidRequest)))
		return Plan{}, errors.Join(findings...)
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		findings = append(findings, stopPreflight(fmt.Errorf("begin read-only snapshot: %w", err)))
		return Plan{}, errors.Join(findings...)
	}
	defer tx.Rollback()

	fromID, fromErr := accountantID(ctx, tx, req.From)
	if fromErr != nil {
		findings = append(findings, fmt.Errorf("source account: %w", fromErr))
		if preflightStopped(fromErr) {
			return Plan{}, errors.Join(findings...)
		}
	}
	toID, toErr := accountantID(ctx, tx, req.To)
	if toErr != nil {
		findings = append(findings, fmt.Errorf("target account: %w", toErr))
	}
	if fromErr != nil || toErr != nil {
		return Plan{}, errors.Join(findings...)
	}
	if fromID == toID {
		findings = append(findings, ErrIdenticalAccounts)
		return Plan{}, errors.Join(findings...)
	}

	plan := Plan{From: req.From, To: req.To, PairingCleared: true}
	for _, pib := range validPIBs {
		item, itemErr := planPIB(ctx, tx, fromID, toID, pib)
		if itemErr != nil {
			findings = append(findings, itemErr)
			if preflightStopped(itemErr) {
				return Plan{}, errors.Join(findings...)
			}
			continue
		}
		plan.Items = append(plan.Items, item)
		addCounts(&plan.Counts, item.Counts)
	}
	if len(findings) != 0 {
		return Plan{}, errors.Join(findings...)
	}
	return plan, nil
}

func accountantID(ctx context.Context, tx *sql.Tx, email string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRowContext(ctx, `SELECT id FROM accountants WHERE email = $1`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("%w: %s", ErrAccountantNotFound, email)
	}
	if err != nil {
		return uuid.Nil, stopPreflight(fmt.Errorf("accountant lookup: %w", err))
	}
	return id, nil
}

func planPIB(ctx context.Context, tx *sql.Tx, from, to uuid.UUID, pib string) (PlanItem, error) {
	var item PlanItem
	var findings []error
	var profile uuid.UUID
	var name string
	var n int
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM managed_entrepreneurs WHERE accountant_id=$1 AND pib=$2 ORDER BY id`, from, pib)
	if err != nil {
		return item, stopPreflight(fmt.Errorf("source profile lookup: %w", err))
	}
	for rows.Next() {
		n++
		if err := rows.Scan(&profile, &name); err != nil {
			rows.Close()
			return item, stopPreflight(fmt.Errorf("source profile scan: %w", err))
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return item, stopPreflight(fmt.Errorf("source profile rows: %w", err))
	}
	if err := rows.Close(); err != nil {
		return item, stopPreflight(fmt.Errorf("close source profile rows: %w", err))
	}
	if n != 1 {
		findings = append(findings, fmt.Errorf("PIB %s: %w", pib, ErrSourcePIBNotFound))
	}
	var targetCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM managed_entrepreneurs WHERE accountant_id=$1 AND pib=$2`, to, pib).Scan(&targetCount); err != nil {
		return item, errors.Join(append(findings, stopPreflight(fmt.Errorf("target lookup: %w", err)))...)
	}
	if targetCount != 0 {
		findings = append(findings, fmt.Errorf("PIB %s: %w", pib, ErrTargetPIBConflict))
	}
	if n != 1 {
		return item, errors.Join(findings...)
	}

	item.PIB, item.SourceName, item.PairingCleared = pib, name, true
	item.Counts.Profiles = 1
	p, err := readProfile(ctx, tx, from, pib, sourceNoLock)
	if err != nil {
		if !errors.Is(err, ErrSourcePIBNotFound) {
			err = stopPreflight(err)
		}
		return item, errors.Join(append(findings, err)...)
	}
	if err := validateChildren(ctx, tx, profile, from, p.user, p.paired, &item.Counts); err != nil {
		findings = append(findings, err)
	}
	if len(findings) != 0 {
		return item, errors.Join(findings...)
	}
	slips, books, entries, histories, merges, err := readGraph(ctx, tx, p.id, from, p.user, p.paired, sourceNoLock)
	if err != nil {
		if !errors.Is(err, ErrOwnershipCorruption) && !errors.Is(err, ErrUnsupportedSourceState) && !errors.Is(err, ErrUnsupportedHistoryActor) {
			err = stopPreflight(err)
		}
		return item, errors.Join(append(findings, err)...)
	}
	item.SourceFingerprint, err = fingerprintSource(p, slips, books, entries, histories, merges)
	if err != nil {
		return PlanItem{}, stopPreflight(fmt.Errorf("source fingerprint: %w", err))
	}
	return item, nil
}

func validateChildren(ctx context.Context, tx *sql.Tx, profile, accountant uuid.UUID, entrepreneurUser sql.NullString, pairedAt sql.NullTime, c *Counts) error {
	var findings []error
	var slipIDs []uuid.UUID
	slips := make(map[uuid.UUID]struct{})
	rows, err := tx.QueryContext(ctx, `SELECT id, managed_entrepreneur_id, entrepreneur_user_id FROM slip_records WHERE managed_entrepreneur_id=$1 ORDER BY id`, profile)
	if err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("managed slips: %w", err)))...)
	}
	for rows.Next() {
		var id uuid.UUID
		var managed, user sql.NullString
		if err := rows.Scan(&id, &managed, &user); err != nil {
			rows.Close()
			return errors.Join(append(findings, stopPreflight(fmt.Errorf("slip scan: %w", err)))...)
		}
		if !managed.Valid || user.Valid {
			findings = append(findings, fmt.Errorf("slip %s: %w", id, ErrOwnershipCorruption))
		}
		slips[id] = struct{}{}
		slipIDs = append(slipIDs, id)
		c.Slips++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("slip rows: %w", err)))...)
	}
	if err := rows.Close(); err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("close slip rows: %w", err)))...)
	}

	books := make(map[uuid.UUID]struct{})
	rows, err = tx.QueryContext(ctx, `SELECT id, managed_entrepreneur_id, entrepreneur_user_id, merged_at FROM kpo_books WHERE managed_entrepreneur_id=$1 ORDER BY year, id`, profile)
	if err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("managed books: %w", err)))...)
	}
	for rows.Next() {
		var id uuid.UUID
		var managed, user sql.NullString
		var merged sql.NullTime
		if err := rows.Scan(&id, &managed, &user, &merged); err != nil {
			rows.Close()
			return errors.Join(append(findings, stopPreflight(fmt.Errorf("book scan: %w", err)))...)
		}
		if !managed.Valid || user.Valid {
			findings = append(findings, fmt.Errorf("book %s: %w", id, ErrOwnershipCorruption))
		}
		if merged.Valid {
			findings = append(findings, fmt.Errorf("book %s: %w", id, ErrUnsupportedSourceState))
		}
		books[id] = struct{}{}
		c.Books++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("book rows: %w", err)))...)
	}
	if err := rows.Close(); err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("close book rows: %w", err)))...)
	}

	rows, err = tx.QueryContext(ctx, `SELECT ke.kpo_book_id, ke.rate_status FROM kpo_entries ke JOIN kpo_books kb ON kb.id=ke.kpo_book_id WHERE kb.managed_entrepreneur_id=$1 ORDER BY ke.kpo_book_id, ke.position, ke.id`, profile)
	if err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("entries: %w", err)))...)
	}
	for rows.Next() {
		var book uuid.UUID
		var status string
		if err := rows.Scan(&book, &status); err != nil {
			rows.Close()
			return errors.Join(append(findings, stopPreflight(fmt.Errorf("entry scan: %w", err)))...)
		}
		if _, ok := books[book]; !ok || status != "applied" && status != "pending" {
			if ok {
				findings = append(findings, fmt.Errorf("entry book %s: %w", book, ErrUnsupportedSourceState))
			} else {
				findings = append(findings, fmt.Errorf("entry book %s: %w", book, ErrOwnershipCorruption))
			}
		}
		c.Entries++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("entry rows: %w", err)))...)
	}
	if err := rows.Close(); err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("close entry rows: %w", err)))...)
	}

	for _, slip := range slipIDs {
		rows, err = tx.QueryContext(ctx, `SELECT actor_type, actor_id FROM slip_history WHERE slip_id=$1 ORDER BY changed_at, id`, slip)
		if err != nil {
			return errors.Join(append(findings, stopPreflight(fmt.Errorf("slip history: %w", err)))...)
		}
		for rows.Next() {
			var typ string
			var actor uuid.UUID
			if err := rows.Scan(&typ, &actor); err != nil {
				rows.Close()
				return errors.Join(append(findings, stopPreflight(fmt.Errorf("history scan: %w", err)))...)
			}
			if err := validateHistoryActor(typ, actor, accountant, entrepreneurUser, pairedAt); err != nil {
				findings = append(findings, fmt.Errorf("slip %s history: %w", slip, err))
			}
			c.History++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return errors.Join(append(findings, stopPreflight(fmt.Errorf("history rows: %w", err)))...)
		}
		if err := rows.Close(); err != nil {
			return errors.Join(append(findings, stopPreflight(fmt.Errorf("close history rows: %w", err)))...)
		}
	}
	var merges int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM slip_merges WHERE managed_entrepreneur_id=$1`, profile).Scan(&merges); err != nil {
		return errors.Join(append(findings, stopPreflight(fmt.Errorf("merge markers: %w", err)))...)
	}
	c.OmittedMerges = merges
	if len(findings) != 0 {
		return errors.Join(findings...)
	}
	return nil
}

func validateHistoryActor(actorType string, actorID, accountant uuid.UUID, entrepreneurUser sql.NullString, pairedAt sql.NullTime) error {
	if actorID == uuid.Nil {
		return ErrUnsupportedHistoryActor
	}
	switch actorType {
	case "accountant":
		if actorID != accountant {
			return ErrUnsupportedHistoryActor
		}
	case "entrepreneur":
		if !entrepreneurUser.Valid || !pairedAt.Valid {
			return ErrUnsupportedHistoryActor
		}
		userID, err := uuid.Parse(entrepreneurUser.String)
		if err != nil || userID == uuid.Nil || actorID != userID {
			return ErrUnsupportedHistoryActor
		}
	default:
		return ErrUnsupportedHistoryActor
	}
	return nil
}

func addCounts(total *Counts, c Counts) {
	total.Profiles += c.Profiles
	total.Slips += c.Slips
	total.Books += c.Books
	total.Entries += c.Entries
	total.History += c.History
	total.OmittedMerges += c.OmittedMerges
}
