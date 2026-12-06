package accountantcopy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type copyProfile struct {
	id                                                      uuid.UUID
	name, pib, title, address, bank, mb, taxpayer, activity string
	created                                                 time.Time
	user                                                    sql.NullString
	paired                                                  sql.NullTime
}
type copySlip struct {
	id                                                                        uuid.UUID
	payment, amount, currency, purpose, payeeAccount, reference, payee, payer string
	year                                                                      int
	advance                                                                   bool
	generated                                                                 time.Time
}
type copyBook struct {
	id                uuid.UUID
	year              int
	finalized, merged sql.NullTime
	created           time.Time
}
type copyEntry struct {
	id, bookID                                 uuid.UUID
	position                                   int
	collection                                 time.Time
	invoice, description                       string
	product, service, origProduct, origService string
	currency                                   string
	rateUnit                                   int
	rateMiddle                                 string
	rateDate, rateFetched                      time.Time
	rateURL, rateStatus                        string
	created                                    time.Time
}
type copyHistory struct {
	id, slipID       uuid.UUID
	event, actorType string
	actorID          uuid.UUID
	changes          []byte
	changed          time.Time
}

type sourceSnapshot struct {
	Profile   copyProfile
	Slips     []copySlip
	Books     []copyBook
	Entries   []copyEntry
	Histories []copyHistory
	Merges    int
}

type sourceLockMode bool

const (
	sourceNoLock   sourceLockMode = false
	sourceForShare sourceLockMode = true
)

func sourceLockClause(mode sourceLockMode) string {
	if mode == sourceForShare {
		return " FOR SHARE"
	}
	return ""
}

func fingerprintSource(p copyProfile, slips []copySlip, books []copyBook, entries []copyEntry, histories []copyHistory, merges int) (string, error) {
	data := []byte(fmt.Sprintf("%#v", sourceSnapshot{p, slips, books, entries, histories, merges}))
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Apply begins and owns a serializable transaction for callers that do not
// need to coordinate the transaction with other work.
func (s *Service) Apply(ctx context.Context, req Request, plan Plan) (Report, error) {
	if req.DryRun {
		return rolledBackReport(req, plan), fmt.Errorf("%w: apply requested with dry-run", ErrInvalidRequest)
	}
	if s == nil || s.db == nil {
		return rolledBackReport(req, plan), fmt.Errorf("%w: database is nil", ErrInvalidRequest)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return rolledBackReport(req, plan), fmt.Errorf("begin copy transaction: %w", err)
	}
	report, err := s.ApplyTx(ctx, tx, req, plan)
	if err != nil {
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			err = fmt.Errorf("%w (rollback: %w)", err, rollbackErr)
		}
		return report, err
	}
	if err = tx.Commit(); err != nil {
		_ = tx.Rollback()
		report.Status = StatusRolledBack
		report.Committed = false
		report.RolledBack = true
		return report, fmt.Errorf("commit copy transaction: %w", err)
	}
	report.Status = StatusCommitted
	report.Committed = true
	report.RolledBack = false
	return report, nil
}

func rolledBackReport(req Request, plan Plan) Report {
	return Report{Status: StatusRolledBack, From: req.From, To: req.To, Items: plan.Items, PairingCleared: plan.PairingCleared,
		Counts: Counts{OmittedMerges: plan.Counts.OmittedMerges}, RolledBack: true}
}

// ApplyTx validates and applies a plan using only the caller-owned transaction.
// It never begins, commits, or rolls back tx. A successful report is planned
// until the caller commits tx and finalizes the report.
func (s *Service) ApplyTx(ctx context.Context, tx *sql.Tx, req Request, plan Plan) (Report, error) {
	report := rolledBackReport(req, plan)
	fail := func(err error) (Report, error) {
		report.Counts = Counts{OmittedMerges: plan.Counts.OmittedMerges}
		report.Committed = false
		report.RolledBack = true
		report.Status = StatusRolledBack
		return report, err
	}
	if req.DryRun {
		return fail(fmt.Errorf("%w: apply requested with dry-run", ErrInvalidRequest))
	}
	if tx == nil {
		return fail(fmt.Errorf("%w: transaction is nil", ErrInvalidRequest))
	}
	if req.From != plan.From || req.To != plan.To || len(req.PIBs) != len(plan.Items) {
		return fail(fmt.Errorf("%w: plan does not match request", ErrInvalidRequest))
	}
	for i, pib := range req.PIBs {
		if plan.Items[i].PIB != pib || !plan.Items[i].PairingCleared {
			return fail(fmt.Errorf("%w: plan item %d does not match approved copy scope", ErrInvalidRequest, i))
		}
	}
	if !plan.PairingCleared {
		return fail(fmt.Errorf("%w: plan does not clear pairing", ErrInvalidRequest))
	}

	// Lock both account rows in deterministic order. Besides serializing copies,
	// this makes the target absence check safe against concurrent inserts.
	var fromID, toID uuid.UUID
	var err error
	// Always acquire the pair in email order so opposite-direction operations
	// cannot deadlock while taking the account locks.
	if req.From < req.To {
		if err = lockAccount(ctx, tx, req.From, &fromID); err != nil {
			return fail(err)
		}
		if err = lockAccount(ctx, tx, req.To, &toID); err != nil {
			return fail(err)
		}
	} else {
		if err = lockAccount(ctx, tx, req.To, &toID); err != nil {
			return fail(err)
		}
		if err = lockAccount(ctx, tx, req.From, &fromID); err != nil {
			return fail(err)
		}
	}
	if fromID == toID {
		return fail(ErrIdenticalAccounts)
	}

	for i, item := range plan.Items {
		p, err := readProfile(ctx, tx, fromID, item.PIB, sourceForShare)
		if err != nil {
			return fail(err)
		}
		var conflict int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM managed_entrepreneurs WHERE accountant_id=$1 AND pib=$2`, toID, item.PIB).Scan(&conflict); err != nil {
			return fail(fmt.Errorf("revalidate target %s: %w", item.PIB, err))
		}
		if conflict != 0 {
			return fail(fmt.Errorf("%w: PIB %s", ErrTargetPIBConflict, item.PIB))
		}

		slips, books, entries, histories, merges, err := readGraph(ctx, tx, p.id, fromID, p.user, p.paired, sourceForShare)
		if err != nil {
			return fail(err)
		}
		got := Counts{Profiles: 1, Slips: len(slips), Books: len(books), Entries: len(entries), History: len(histories), OmittedMerges: merges}
		if got != item.Counts {
			return fail(fmt.Errorf("%w: source graph changed for PIB %s", ErrStalePlan, item.PIB))
		}
		fingerprint, err := fingerprintSource(p, slips, books, entries, histories, merges)
		if err != nil {
			return fail(fmt.Errorf("source fingerprint: %w", err))
		}
		if err = verifyProfilePlan(p, item, fingerprint); err != nil {
			return fail(err)
		}
		if err = copyOne(ctx, tx, p, fromID, toID, slips, books, entries, histories); err != nil {
			return fail(fmt.Errorf("copy PIB %s: %w", item.PIB, err))
		}
		report.Counts.Profiles += got.Profiles
		report.Counts.Slips += got.Slips
		report.Counts.Books += got.Books
		report.Counts.Entries += got.Entries
		report.Counts.History += got.History
		_ = i
	}
	if report.Counts != plan.Counts {
		return fail(fmt.Errorf("%w: inserted counts do not match plan", ErrUnsupportedSourceState))
	}
	// The caller owns finalization. Do not report this as committed until its
	// transaction commit has returned nil.
	report.Status, report.Committed, report.RolledBack, report.Counts = StatusPlanned, false, false, plan.Counts
	return report, nil
}

func lockAccount(ctx context.Context, tx *sql.Tx, email string, id *uuid.UUID) error {
	var got uuid.UUID
	err := tx.QueryRowContext(ctx, `SELECT id FROM accountants WHERE email=$1 FOR UPDATE`, email).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrAccountantNotFound, email)
	}
	if err != nil {
		return fmt.Errorf("account lookup: %w", err)
	}
	*id = got
	return nil
}
func readProfile(ctx context.Context, tx *sql.Tx, accountant uuid.UUID, pib string, lockMode sourceLockMode) (copyProfile, error) {
	var p copyProfile
	err := tx.QueryRowContext(ctx, `SELECT id,name,pib,title,address,bank_account,mb,taxpayer_code,activity_code,created_at,entrepreneur_user_id,paired_at FROM managed_entrepreneurs WHERE accountant_id=$1 AND pib=$2`+sourceLockClause(lockMode), accountant, pib).Scan(&p.id, &p.name, &p.pib, &p.title, &p.address, &p.bank, &p.mb, &p.taxpayer, &p.activity, &p.created, &p.user, &p.paired)
	if errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("%w: PIB %s", ErrSourcePIBNotFound, pib)
	}
	if err != nil {
		return p, fmt.Errorf("source profile: %w", err)
	}
	return p, nil
}
func verifyProfilePlan(p copyProfile, item PlanItem, fingerprint string) error {
	if p.pib != item.PIB || p.name != item.SourceName || fingerprint != item.SourceFingerprint {
		return fmt.Errorf("%w: source profile or graph changed for PIB %s", ErrStalePlan, item.PIB)
	}
	return nil
}

func readGraph(ctx context.Context, tx *sql.Tx, profile, accountant uuid.UUID, entrepreneurUser sql.NullString, pairedAt sql.NullTime, lockMode sourceLockMode) ([]copySlip, []copyBook, []copyEntry, []copyHistory, int, error) {
	var corrupt int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM slip_records WHERE managed_entrepreneur_id=$1 AND entrepreneur_user_id IS NOT NULL`, profile).Scan(&corrupt); err != nil {
		return nil, nil, nil, nil, 0, fmt.Errorf("validate slip ownership: %w", err)
	}
	if corrupt != 0 {
		return nil, nil, nil, nil, 0, ErrOwnershipCorruption
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM kpo_books WHERE managed_entrepreneur_id=$1 AND entrepreneur_user_id IS NOT NULL`, profile).Scan(&corrupt); err != nil {
		return nil, nil, nil, nil, 0, fmt.Errorf("validate book ownership: %w", err)
	}
	if corrupt != 0 {
		return nil, nil, nil, nil, 0, ErrOwnershipCorruption
	}
	var slips []copySlip
	rows, err := tx.QueryContext(ctx, `SELECT id,payment_code,amount,currency,purpose,payee_account,reference,payee,payer,year,advance,generated_at FROM slip_records WHERE managed_entrepreneur_id=$1 AND entrepreneur_user_id IS NULL ORDER BY id`+sourceLockClause(lockMode), profile)
	if err != nil {
		return nil, nil, nil, nil, 0, fmt.Errorf("read slips: %w", err)
	}
	for rows.Next() {
		var x copySlip
		if err = rows.Scan(&x.id, &x.payment, &x.amount, &x.currency, &x.purpose, &x.payeeAccount, &x.reference, &x.payee, &x.payer, &x.year, &x.advance, &x.generated); err != nil {
			rows.Close()
			return nil, nil, nil, nil, 0, fmt.Errorf("scan slip: %w", err)
		}
		slips = append(slips, x)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, nil, nil, nil, 0, fmt.Errorf("read slips: %w", err)
	}
	rows.Close()
	var books []copyBook
	rows, err = tx.QueryContext(ctx, `SELECT id,year,finalized_at,merged_at,created_at FROM kpo_books WHERE managed_entrepreneur_id=$1 AND entrepreneur_user_id IS NULL ORDER BY year,id`+sourceLockClause(lockMode), profile)
	if err != nil {
		return nil, nil, nil, nil, 0, fmt.Errorf("read books: %w", err)
	}
	for rows.Next() {
		var x copyBook
		if err = rows.Scan(&x.id, &x.year, &x.finalized, &x.merged, &x.created); err != nil {
			rows.Close()
			return nil, nil, nil, nil, 0, err
		}
		if x.merged.Valid {
			return nil, nil, nil, nil, 0, ErrUnsupportedSourceState
		}
		books = append(books, x)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, nil, nil, nil, 0, fmt.Errorf("read books: %w", err)
	}
	rows.Close()
	bookSet := map[uuid.UUID]bool{}
	for _, b := range books {
		bookSet[b.id] = true
	}
	var entries []copyEntry
	rows, err = tx.QueryContext(ctx, `SELECT id,kpo_book_id,position,collection_date,invoice_number,description,product_revenue,service_revenue,original_product_revenue,original_service_revenue,currency,rate_unit,rate_middle,rate_effective_date,rate_fetched_at,rate_source_url,rate_status,created_at FROM kpo_entries WHERE kpo_book_id IN (SELECT id FROM kpo_books WHERE managed_entrepreneur_id=$1 AND entrepreneur_user_id IS NULL) ORDER BY kpo_book_id,position,id`+sourceLockClause(lockMode), profile)
	if err != nil {
		return nil, nil, nil, nil, 0, err
	}
	for rows.Next() {
		var x copyEntry
		var book uuid.UUID
		if err = rows.Scan(&x.id, &book, &x.position, &x.collection, &x.invoice, &x.description, &x.product, &x.service, &x.origProduct, &x.origService, &x.currency, &x.rateUnit, &x.rateMiddle, &x.rateDate, &x.rateFetched, &x.rateURL, &x.rateStatus, &x.created); err != nil {
			rows.Close()
			return nil, nil, nil, nil, 0, err
		}
		if !bookSet[book] {
			rows.Close()
			return nil, nil, nil, nil, 0, ErrOwnershipCorruption
		}
		x.bookID = book
		entries = append(entries, x)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, nil, nil, nil, 0, fmt.Errorf("read entries: %w", err)
	}
	rows.Close()
	var histories []copyHistory
	for _, sl := range slips {
		hrows, e := tx.QueryContext(ctx, `SELECT id,event,actor_type,actor_id,changes,changed_at FROM slip_history WHERE slip_id=$1 ORDER BY changed_at,id`+sourceLockClause(lockMode), sl.id)
		if e != nil {
			return nil, nil, nil, nil, 0, fmt.Errorf("read slip history: %w", e)
		}
		for hrows.Next() {
			var h copyHistory
			if e = hrows.Scan(&h.id, &h.event, &h.actorType, &h.actorID, &h.changes, &h.changed); e != nil {
				hrows.Close()
				return nil, nil, nil, nil, 0, e
			}
			if err := validateHistoryActor(h.actorType, h.actorID, accountant, entrepreneurUser, pairedAt); err != nil {
				hrows.Close()
				return nil, nil, nil, nil, 0, err
			}
			h.slipID = sl.id
			histories = append(histories, h)
		}
		if e = hrows.Err(); e != nil {
			hrows.Close()
			return nil, nil, nil, nil, 0, fmt.Errorf("read history rows: %w", e)
		}
		hrows.Close()
	}
	var merges int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM slip_merges WHERE managed_entrepreneur_id=$1`, profile).Scan(&merges); err != nil {
		return nil, nil, nil, nil, 0, fmt.Errorf("read merge markers: %w", err)
	}
	_ = accountant
	return slips, books, entries, histories, merges, nil
}

func copyOne(ctx context.Context, tx *sql.Tx, p copyProfile, sourceAccountant, target uuid.UUID, slips []copySlip, books []copyBook, entries []copyEntry, histories []copyHistory) error {
	// Allocate every mapping before writing children.  In particular, no child
	// mapping is derived from slice order or from a source identifier.
	profileMap := map[uuid.UUID]uuid.UUID{p.id: uuid.New()}
	if len(profileMap) != 1 {
		return fmt.Errorf("profile map cardinality mismatch")
	}
	if err := insertOne(ctx, tx, `INSERT INTO managed_entrepreneurs (id,accountant_id,name,pib,title,address,bank_account,mb,taxpayer_code,activity_code,entrepreneur_user_id,paired_at,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NULL,NULL,$11)`, profileMap[p.id], target, p.name, p.pib, p.title, p.address, p.bank, p.mb, p.taxpayer, p.activity, p.created); err != nil {
		return err
	}
	slipMap := make(map[uuid.UUID]uuid.UUID, len(slips))
	for _, s := range slips {
		if _, exists := slipMap[s.id]; exists {
			return fmt.Errorf("duplicate source slip %s", s.id)
		}
		slipMap[s.id] = uuid.New()
	}
	if len(slipMap) != len(slips) {
		return fmt.Errorf("slip map cardinality mismatch")
	}
	for _, s := range slips {
		if err := insertOne(ctx, tx, `INSERT INTO slip_records (id,managed_entrepreneur_id,entrepreneur_user_id,payment_code,amount,currency,purpose,payee_account,reference,payee,payer,year,advance,generated_at) VALUES ($1,$2,NULL,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`, slipMap[s.id], profileMap[p.id], s.payment, s.amount, s.currency, s.purpose, s.payeeAccount, s.reference, s.payee, s.payer, s.year, s.advance, s.generated); err != nil {
			return err
		}
	}
	bookMap := make(map[uuid.UUID]uuid.UUID, len(books))
	for _, b := range books {
		if _, exists := bookMap[b.id]; exists {
			return fmt.Errorf("duplicate source book %s", b.id)
		}
		bookMap[b.id] = uuid.New()
	}
	if len(bookMap) != len(books) {
		return fmt.Errorf("book map cardinality mismatch")
	}
	for _, b := range books {
		if err := insertOne(ctx, tx, `INSERT INTO kpo_books (id,managed_entrepreneur_id,entrepreneur_user_id,year,finalized_at,merged_at,created_at) VALUES ($1,$2,NULL,$3,$4,NULL,$5)`, bookMap[b.id], profileMap[p.id], b.year, b.finalized, b.created); err != nil {
			return err
		}
	}
	entryMap := make(map[uuid.UUID]uuid.UUID, len(entries))
	for _, e := range entries {
		if _, exists := entryMap[e.id]; exists {
			return fmt.Errorf("duplicate source entry %s", e.id)
		}
		book, exists := bookMap[e.bookID]
		if !exists {
			return fmt.Errorf("entry %s references unmapped book %s", e.id, e.bookID)
		}
		_ = book
		entryMap[e.id] = uuid.New()
	}
	if len(entryMap) != len(entries) {
		return fmt.Errorf("entry map cardinality mismatch")
	}
	for _, e := range entries {
		if err := insertOne(ctx, tx, `INSERT INTO kpo_entries (id,kpo_book_id,position,collection_date,invoice_number,description,product_revenue,service_revenue,original_product_revenue,original_service_revenue,currency,rate_unit,rate_middle,rate_effective_date,rate_fetched_at,rate_source_url,rate_status,created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`, entryMap[e.id], bookMap[e.bookID], e.position, e.collection, e.invoice, e.description, e.product, e.service, e.origProduct, e.origService, e.currency, e.rateUnit, e.rateMiddle, e.rateDate, e.rateFetched, e.rateURL, e.rateStatus, e.created); err != nil {
			return err
		}
	}
	historyMap := make(map[uuid.UUID]uuid.UUID, len(histories))
	for _, h := range histories {
		if _, exists := historyMap[h.id]; exists {
			return fmt.Errorf("duplicate source history %s", h.id)
		}
		if _, exists := slipMap[h.slipID]; !exists {
			return fmt.Errorf("history %s references unmapped slip %s", h.id, h.slipID)
		}
		historyMap[h.id] = uuid.New()
	}
	if len(historyMap) != len(histories) {
		return fmt.Errorf("history map cardinality mismatch")
	}
	for _, h := range histories {
		actor := h.actorID
		if h.actorType == "accountant" && actor == sourceAccountant {
			actor = target
		}
		if err := insertOne(ctx, tx, `INSERT INTO slip_history (id,slip_id,event,actor_type,actor_id,changes,changed_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`, historyMap[h.id], slipMap[h.slipID], h.event, h.actorType, actor, h.changes, h.changed); err != nil {
			return err
		}
	}
	return nil
}

func insertOne(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("verify inserted row count: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("expected one inserted row, got %d", n)
	}
	return nil
}
