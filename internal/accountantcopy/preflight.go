package accountantcopy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"buh/internal/validate"

	"github.com/google/uuid"
)

// Preflight deliberately uses only read-only SQL. It does not use the normal
// repositories: their upsert methods are intentionally permissive for this
// operation.
func (s *Service) Preflight(ctx context.Context, req Request) (Plan, error) {
	if len(req.PIBs) == 0 {
		return Plan{}, ErrEmptyInput
	}
	seen := make(map[string]struct{}, len(req.PIBs))
	for _, pib := range req.PIBs {
		if !validate.PIB(pib) {
			return Plan{}, fmt.Errorf("%w: %q", ErrInvalidPIB, pib)
		}
		if _, ok := seen[pib]; ok {
			return Plan{}, fmt.Errorf("%w: %q", ErrDuplicatePIB, pib)
		}
		seen[pib] = struct{}{}
	}
	if len(req.PIBs) > MaxPIBs {
		return Plan{}, fmt.Errorf("%w: limit is %d", ErrTooManyPIBs, MaxPIBs)
	}
	if req.From == "" || req.To == "" {
		return Plan{}, ErrInvalidRequest
	}
	if req.From == req.To {
		return Plan{}, ErrIdenticalAccounts
	}
	if s == nil || s.db == nil {
		return Plan{}, fmt.Errorf("%w: database is nil", ErrInvalidRequest)
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return Plan{}, fmt.Errorf("begin read-only snapshot: %w", err)
	}
	defer tx.Rollback()

	fromID, err := accountantID(ctx, tx, req.From)
	if err != nil {
		return Plan{}, err
	}
	toID, err := accountantID(ctx, tx, req.To)
	if err != nil {
		return Plan{}, err
	}
	if fromID == toID {
		return Plan{}, ErrIdenticalAccounts
	}

	plan := Plan{From: req.From, To: req.To, PairingCleared: true}
	for _, pib := range req.PIBs {
		item, err := planPIB(ctx, tx, fromID, toID, pib)
		if err != nil {
			return Plan{}, err
		}
		plan.Items = append(plan.Items, item)
		addCounts(&plan.Counts, item.Counts)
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
		return uuid.Nil, fmt.Errorf("accountant lookup: %w", err)
	}
	return id, nil
}

func planPIB(ctx context.Context, tx *sql.Tx, from, to uuid.UUID, pib string) (PlanItem, error) {
	var item PlanItem
	var profile uuid.UUID
	var name string
	var n int
	rows, err := tx.QueryContext(ctx, `SELECT id, name FROM managed_entrepreneurs WHERE accountant_id=$1 AND pib=$2 ORDER BY id`, from, pib)
	if err != nil {
		return item, fmt.Errorf("source profile lookup: %w", err)
	}
	for rows.Next() {
		n++
		if err := rows.Scan(&profile, &name); err != nil {
			rows.Close()
			return item, fmt.Errorf("source profile scan: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return item, fmt.Errorf("source profile rows: %w", err)
	}
	rows.Close()
	if n != 1 {
		return item, fmt.Errorf("%w: PIB %s", ErrSourcePIBNotFound, pib)
	}
	var targetCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM managed_entrepreneurs WHERE accountant_id=$1 AND pib=$2`, to, pib).Scan(&targetCount); err != nil {
		return item, fmt.Errorf("target lookup: %w", err)
	}
	if targetCount != 0 {
		return item, fmt.Errorf("%w: PIB %s", ErrTargetPIBConflict, pib)
	}

	item.PIB, item.SourceName, item.PairingCleared = pib, name, true
	item.Counts.Profiles = 1
	p, err := readProfile(ctx, tx, from, pib, sourceNoLock)
	if err != nil {
		return PlanItem{}, err
	}
	if err := validateChildren(ctx, tx, profile, from, p.user, p.paired, &item.Counts); err != nil {
		return PlanItem{}, err
	}
	slips, books, entries, histories, merges, err := readGraph(ctx, tx, p.id, from, p.user, p.paired, sourceNoLock)
	if err != nil {
		return PlanItem{}, err
	}
	item.SourceFingerprint, err = fingerprintSource(p, slips, books, entries, histories, merges)
	if err != nil {
		return PlanItem{}, fmt.Errorf("source fingerprint: %w", err)
	}
	return item, nil
}

func validateChildren(ctx context.Context, tx *sql.Tx, profile, accountant uuid.UUID, entrepreneurUser sql.NullString, pairedAt sql.NullTime, c *Counts) error {
	slips := make(map[uuid.UUID]struct{})
	rows, err := tx.QueryContext(ctx, `SELECT id, managed_entrepreneur_id, entrepreneur_user_id FROM slip_records WHERE managed_entrepreneur_id=$1 ORDER BY id`, profile)
	if err != nil {
		return fmt.Errorf("managed slips: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		var managed, user sql.NullString
		if err := rows.Scan(&id, &managed, &user); err != nil {
			rows.Close()
			return fmt.Errorf("slip scan: %w", err)
		}
		if !managed.Valid || user.Valid {
			rows.Close()
			return ErrOwnershipCorruption
		}
		slips[id] = struct{}{}
		c.Slips++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("slip rows: %w", err)
	}
	rows.Close()

	books := make(map[uuid.UUID]struct{})
	rows, err = tx.QueryContext(ctx, `SELECT id, managed_entrepreneur_id, entrepreneur_user_id, merged_at FROM kpo_books WHERE managed_entrepreneur_id=$1 ORDER BY year, id`, profile)
	if err != nil {
		return fmt.Errorf("managed books: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		var managed, user sql.NullString
		var merged sql.NullTime
		if err := rows.Scan(&id, &managed, &user, &merged); err != nil {
			rows.Close()
			return fmt.Errorf("book scan: %w", err)
		}
		if !managed.Valid || user.Valid {
			rows.Close()
			return ErrOwnershipCorruption
		}
		if merged.Valid {
			rows.Close()
			return ErrUnsupportedSourceState
		}
		books[id] = struct{}{}
		c.Books++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("book rows: %w", err)
	}
	rows.Close()

	rows, err = tx.QueryContext(ctx, `SELECT ke.kpo_book_id, ke.rate_status FROM kpo_entries ke JOIN kpo_books kb ON kb.id=ke.kpo_book_id WHERE kb.managed_entrepreneur_id=$1 ORDER BY ke.kpo_book_id, ke.position, ke.id`, profile)
	if err != nil {
		return fmt.Errorf("entries: %w", err)
	}
	for rows.Next() {
		var book uuid.UUID
		var status string
		if err := rows.Scan(&book, &status); err != nil {
			rows.Close()
			return fmt.Errorf("entry scan: %w", err)
		}
		if _, ok := books[book]; !ok || status != "applied" && status != "pending" {
			rows.Close()
			if ok {
				return ErrUnsupportedSourceState
			}
			return ErrOwnershipCorruption
		}
		c.Entries++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("entry rows: %w", err)
	}
	rows.Close()

	for slip := range slips {
		rows, err = tx.QueryContext(ctx, `SELECT actor_type, actor_id FROM slip_history WHERE slip_id=$1 ORDER BY changed_at, id`, slip)
		if err != nil {
			return fmt.Errorf("slip history: %w", err)
		}
		for rows.Next() {
			var typ string
			var actor uuid.UUID
			if err := rows.Scan(&typ, &actor); err != nil {
				rows.Close()
				return fmt.Errorf("history scan: %w", err)
			}
			if err := validateHistoryActor(typ, actor, accountant, entrepreneurUser, pairedAt); err != nil {
				rows.Close()
				return err
			}
			c.History++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("history rows: %w", err)
		}
		rows.Close()
	}
	var merges int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM slip_merges WHERE managed_entrepreneur_id=$1`, profile).Scan(&merges); err != nil {
		return fmt.Errorf("merge markers: %w", err)
	}
	c.OmittedMerges = merges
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
