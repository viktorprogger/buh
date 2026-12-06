package accountantcopy_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"buh/internal/accountantcopy"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestApplyRejectsUnapprovedPlanBeforeDatabaseWork(t *testing.T) {
	f := newPreflightFixture(t, fixtureOptions{})
	ctx := context.Background()
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008"}}
	plan, err := f.service.Preflight(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	plan.PairingCleared = false
	report, err := f.service.Apply(ctx, req, plan)
	if !errors.Is(err, accountantcopy.ErrInvalidRequest) {
		t.Fatalf("error = %v, want invalid request", err)
	}
	if report.Status != accountantcopy.StatusRolledBack || !report.RolledBack || report.Committed {
		t.Fatalf("report = %+v, want rolled-back report", report)
	}
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM managed_entrepreneurs WHERE accountant_id=(SELECT id FROM accountants WHERE email=$1)`, req.To).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("plan validation inserted %d target profiles", n)
	}
}

func TestApplyRejectsDryRun(t *testing.T) {
	svc := accountantcopy.NewService(nil)
	plan := accountantcopy.Plan{From: "from@example.com", To: "to@example.com", PairingCleared: true}
	report, err := svc.Apply(context.Background(), accountantcopy.Request{From: plan.From, To: plan.To, DryRun: true}, plan)
	if !errors.Is(err, accountantcopy.ErrInvalidRequest) {
		t.Fatalf("error = %v, want invalid request", err)
	}
	if report.Status != accountantcopy.StatusRolledBack || report.Committed {
		t.Fatalf("report = %+v, want rolled-back report", report)
	}
}

func TestApplyTxCopiesGraphAndRemapsOwnership(t *testing.T) {
	f := newPreflightFixture(t, fixtureOptions{pairedSource: true})
	ctx := context.Background()
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008"}}
	plan, err := f.service.Preflight(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	sourceRows := snapshotSourceRows(t, f.db, req.From, req.PIBs[0])
	userRows := snapshotUserOwnedRows(t, f.db)
	var sourceID, sourceAccount, sourceUser string
	if err := f.db.QueryRow(`SELECT id FROM managed_entrepreneurs WHERE accountant_id=(SELECT id FROM accountants WHERE email=$1) AND pib=$2`, req.From, req.PIBs[0]).Scan(&sourceID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(`SELECT id FROM accountants WHERE email=$1`, req.From).Scan(&sourceAccount); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(`SELECT id FROM entrepreneur_users WHERE email='owner@example.test'`).Scan(&sourceUser); err != nil {
		t.Fatal(err)
	}
	var paired time.Time
	if err := f.db.QueryRow(`SELECT paired_at FROM managed_entrepreneurs WHERE id=$1`, sourceID).Scan(&paired); err != nil {
		t.Fatal(err)
	}
	if !paired.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("source paired_at = %v", paired)
	}

	tx, err := f.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	report, err := f.service.ApplyTx(ctx, tx, req, plan)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if report.Status != accountantcopy.StatusPlanned || report.Committed || report.RolledBack || report.Counts != plan.Counts {
		t.Fatalf("report = %+v", report)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var targetID, targetAccount string
	if err := f.db.QueryRow(`SELECT m.id,a.id FROM managed_entrepreneurs m JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2`, req.To, req.PIBs[0]).Scan(&targetID, &targetAccount); err != nil {
		t.Fatal(err)
	}
	if targetID == sourceID {
		t.Fatal("target profile reused source ID")
	}
	var owner, targetUser sql.NullString
	var targetPaired sql.NullTime
	if err := f.db.QueryRow(`SELECT a.email,m.entrepreneur_user_id,m.paired_at FROM managed_entrepreneurs m JOIN accountants a ON a.id=m.accountant_id WHERE m.id=$1`, targetID).Scan(&owner, &targetUser, &targetPaired); err != nil {
		t.Fatal(err)
	}
	if owner.String != req.To || targetUser.Valid || targetPaired.Valid {
		t.Fatalf("target ownership = owner %q user %v paired %v", owner.String, targetUser, targetPaired)
	}
	var targetMergeCount int
	if err := f.db.QueryRow(`SELECT count(*) FROM slip_merges WHERE managed_entrepreneur_id=$1`, targetID).Scan(&targetMergeCount); err != nil {
		t.Fatal(err)
	}
	if targetMergeCount != 0 {
		t.Fatalf("target slip merges = %d, want 0", targetMergeCount)
	}

	profiles := rows(t, f.db, `SELECT m.id,m.id,row_to_json(m)::text FROM managed_entrepreneurs m WHERE m.id=$1`, targetID)
	if len(profiles) != 1 {
		t.Fatalf("target profiles = %d, want 1", len(profiles))
	}
	sourceProfiles := rows(t, f.db, `SELECT m.id,m.id,row_to_json(m)::text FROM managed_entrepreneurs m WHERE m.id=$1`, sourceID)
	compareRow(t, "profile", sourceProfiles[0], profiles[0], map[string]string{"id": targetID, "accountant_id": targetAccount, "entrepreneur_user_id": "", "paired_at": ""})

	slips := rows(t, f.db, `SELECT s.id,s.managed_entrepreneur_id,row_to_json(s)::text FROM slip_records s WHERE s.managed_entrepreneur_id=$1`, targetID)
	sourceSlips := rows(t, f.db, `SELECT s.id,s.managed_entrepreneur_id,row_to_json(s)::text FROM slip_records s WHERE s.managed_entrepreneur_id=$1`, sourceID)
	slipMap := compareKeyedRows(t, "slip", sourceSlips, slips, "payment_code", map[string]string{"id": "", "managed_entrepreneur_id": targetID, "entrepreneur_user_id": ""})
	books := rows(t, f.db, `SELECT b.id,b.managed_entrepreneur_id,row_to_json(b)::text FROM kpo_books b WHERE b.managed_entrepreneur_id=$1`, targetID)
	sourceBooks := rows(t, f.db, `SELECT b.id,b.managed_entrepreneur_id,row_to_json(b)::text FROM kpo_books b WHERE b.managed_entrepreneur_id=$1`, sourceID)
	bookMap := compareKeyedRows(t, "book", sourceBooks, books, "year", map[string]string{"id": "", "managed_entrepreneur_id": targetID, "entrepreneur_user_id": "", "merged_at": ""})
	entries := rows(t, f.db, `SELECT e.id,e.kpo_book_id,row_to_json(e)::text FROM kpo_entries e JOIN kpo_books b ON b.id=e.kpo_book_id WHERE b.managed_entrepreneur_id=$1`, targetID)
	sourceEntries := rows(t, f.db, `SELECT e.id,e.kpo_book_id,row_to_json(e)::text FROM kpo_entries e JOIN kpo_books b ON b.id=e.kpo_book_id WHERE b.managed_entrepreneur_id=$1`, sourceID)
	sourceEntryMap := keyedRows(t, "entry", sourceEntries, "invoice_number")
	targetEntryMap := keyedRows(t, "entry", entries, "invoice_number")
	if len(sourceEntryMap) != len(targetEntryMap) {
		t.Fatalf("entry keys = %d, want %d", len(targetEntryMap), len(sourceEntryMap))
	}
	for key, source := range sourceEntryMap {
		target, ok := targetEntryMap[key]
		if !ok {
			t.Fatalf("entry key %q missing from target", key)
		}
		compareRow(t, "entry", source, target, map[string]string{"id": target.id, "kpo_book_id": bookMap[source.parent]})
	}
	history := rows(t, f.db, `SELECT h.id,h.slip_id,row_to_json(h)::text FROM slip_history h JOIN slip_records s ON s.id=h.slip_id WHERE s.managed_entrepreneur_id=$1`, targetID)
	sourceHistory := rows(t, f.db, `SELECT h.id,h.slip_id,row_to_json(h)::text FROM slip_history h JOIN slip_records s ON s.id=h.slip_id WHERE s.managed_entrepreneur_id=$1`, sourceID)
	sourceHistoryMap := keyedHistory(t, sourceHistory, sourceSlips)
	targetHistoryMap := keyedHistory(t, history, slips)
	if len(sourceHistoryMap) != len(targetHistoryMap) {
		t.Fatalf("history keys = %d, want %d", len(targetHistoryMap), len(sourceHistoryMap))
	}
	for key, source := range sourceHistoryMap {
		target, ok := targetHistoryMap[key]
		if !ok {
			t.Fatalf("history key %q missing from target", key)
		}
		actor := source.data["actor_id"].(string)
		wantActor := actor
		if actor == sourceAccount {
			wantActor = targetAccount
		}
		compareRow(t, "history", source, target, map[string]string{"id": target.id, "slip_id": slipMap[source.parent], "actor_id": wantActor})
	}
	if after := snapshotSourceRows(t, f.db, req.From, req.PIBs[0]); after != sourceRows {
		t.Fatalf("source rows changed: before=%v after=%v", sourceRows, after)
	}
	if after := snapshotUserOwnedRows(t, f.db); after != userRows {
		t.Fatalf("entrepreneur-user-owned rows changed: before=%v after=%v", userRows, after)
	}
}

type copiedRow struct {
	id, parent string
	data       map[string]any
}

func rows(t *testing.T, db *sql.DB, query string, args ...any) []copiedRow {
	t.Helper()
	rs, err := db.Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []copiedRow
	for rs.Next() {
		var id, parent, raw string
		if err := rs.Scan(&id, &parent, &raw); err != nil {
			t.Fatal(err)
		}
		var data map[string]any
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&data); err != nil {
			t.Fatal(err)
		}
		out = append(out, copiedRow{id: id, parent: parent, data: data})
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func compareRow(t *testing.T, name string, source, target copiedRow, replacements map[string]string) {
	t.Helper()
	want := map[string]any{}
	for k, v := range source.data {
		want[k] = v
	}
	for k, v := range replacements {
		if v == "" {
			want[k] = nil
		} else {
			want[k] = v
		}
	}
	if !reflect.DeepEqual(want, target.data) {
		t.Fatalf("%s %s differs: source=%v target=%v", name, source.id, want, target.data)
	}
	if source.id == target.id {
		t.Fatalf("%s ID was reused: %s", name, source.id)
	}
}

func keyedRows(t *testing.T, name string, rows []copiedRow, field string) map[string]copiedRow {
	t.Helper()
	out := make(map[string]copiedRow, len(rows))
	for _, row := range rows {
		value, ok := row.data[field]
		if !ok {
			t.Fatalf("%s %s has no %s", name, row.id, field)
		}
		key := fmt.Sprint(value)
		if _, exists := out[key]; exists {
			t.Fatalf("duplicate %s key %q", name, key)
		}
		out[key] = row
	}
	return out
}

func compareKeyedRows(t *testing.T, name string, source, target []copiedRow, field string, replacements map[string]string) map[string]string {
	t.Helper()
	src := keyedRows(t, name, source, field)
	dst := keyedRows(t, name, target, field)
	if len(src) != len(dst) {
		t.Fatalf("%s keys = %d, want %d", name, len(dst), len(src))
	}
	ids := make(map[string]string, len(src))
	for key, sourceRow := range src {
		targetRow, ok := dst[key]
		if !ok {
			t.Fatalf("%s key %q missing from target", name, key)
		}
		ids[sourceRow.id] = targetRow.id
		r := make(map[string]string, len(replacements)+1)
		for k, v := range replacements {
			r[k] = v
		}
		r["id"] = targetRow.id
		compareRow(t, name, sourceRow, targetRow, r)
	}
	return ids
}

func keyedHistory(t *testing.T, history, slips []copiedRow) map[string]copiedRow {
	t.Helper()
	slipKeys := make(map[string]string, len(slips))
	for _, slip := range slips {
		slipKeys[slip.id] = fmt.Sprint(slip.data["payment_code"])
	}
	out := make(map[string]copiedRow, len(history))
	for _, row := range history {
		changes, err := json.Marshal(row.data["changes"])
		if err != nil {
			t.Fatalf("history %s changes: %v", row.id, err)
		}
		key := fmt.Sprintf("%s|%v|%v|%v|%s", slipKeys[row.parent], row.data["event"], row.data["actor_type"], row.data["changed_at"], changes)
		if _, exists := out[key]; exists {
			t.Fatalf("duplicate history key %q", key)
		}
		out[key] = row
	}
	return out
}

func snapshotUserOwnedRows(t *testing.T, db *sql.DB) string {
	t.Helper()
	queries := []string{
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT id,email FROM entrepreneur_users) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT id,entrepreneur_user_id,payment_code,amount,currency,purpose,payee_account,reference,payee,payer,year,advance,generated_at FROM slip_records WHERE entrepreneur_user_id IS NOT NULL) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT id,entrepreneur_user_id,year,finalized_at,merged_at,created_at FROM kpo_books WHERE entrepreneur_user_id IS NOT NULL) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT e.id,e.kpo_book_id,e.position,e.collection_date,e.invoice_number,e.description,e.product_revenue,e.service_revenue,e.original_product_revenue,e.original_service_revenue,e.currency,e.rate_unit,e.rate_middle,e.rate_effective_date,e.rate_fetched_at,e.rate_source_url,e.rate_status,e.created_at FROM kpo_entries e JOIN kpo_books b ON b.id=e.kpo_book_id WHERE b.entrepreneur_user_id IS NOT NULL) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT h.id,h.slip_id,h.event,h.actor_type,h.actor_id,h.changes,h.changed_at FROM slip_history h JOIN slip_records s ON s.id=h.slip_id WHERE s.entrepreneur_user_id IS NOT NULL) x`,
	}
	var out strings.Builder
	for _, q := range queries {
		var value string
		if err := db.QueryRow(q).Scan(&value); err != nil {
			t.Fatal(err)
		}
		out.WriteString(value)
		out.WriteByte(0)
	}
	return out.String()
}

func snapshotSourceRows(t *testing.T, db *sql.DB, email, pib string) string {
	t.Helper()
	queries := []string{
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT m.id,m.name,m.pib,m.title,m.address,m.bank_account,m.mb,m.taxpayer_code,m.activity_code,m.entrepreneur_user_id,m.paired_at,m.created_at FROM managed_entrepreneurs m JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT s.id,s.managed_entrepreneur_id,s.entrepreneur_user_id,s.payment_code,s.amount,s.currency,s.purpose,s.payee_account,s.reference,s.payee,s.payer,s.year,s.advance,s.generated_at FROM slip_records s JOIN managed_entrepreneurs m ON m.id=s.managed_entrepreneur_id JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT b.id,b.managed_entrepreneur_id,b.entrepreneur_user_id,b.year,b.finalized_at,b.merged_at,b.created_at FROM kpo_books b JOIN managed_entrepreneurs m ON m.id=b.managed_entrepreneur_id JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT e.id,e.kpo_book_id,e.position,e.collection_date,e.invoice_number,e.description,e.product_revenue,e.service_revenue,e.original_product_revenue,e.original_service_revenue,e.currency,e.rate_unit,e.rate_middle,e.rate_effective_date,e.rate_fetched_at,e.rate_source_url,e.rate_status,e.created_at FROM kpo_entries e JOIN kpo_books b ON b.id=e.kpo_book_id JOIN managed_entrepreneurs m ON m.id=b.managed_entrepreneur_id JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT h.id,h.slip_id,h.event,h.actor_type,h.actor_id,h.changes,h.changed_at FROM slip_history h JOIN slip_records s ON s.id=h.slip_id JOIN managed_entrepreneurs m ON m.id=s.managed_entrepreneur_id JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2) x`,
		`SELECT COALESCE(string_agg(row_to_json(x)::text, '|' ORDER BY x.id::text), '') FROM (SELECT g.id,g.managed_entrepreneur_id,g.year,g.merged_at,g.merged_by FROM slip_merges g JOIN managed_entrepreneurs m ON m.id=g.managed_entrepreneur_id JOIN accountants a ON a.id=m.accountant_id WHERE a.email=$1 AND m.pib=$2) x`,
	}
	var out strings.Builder
	for _, q := range queries {
		var value string
		if err := db.QueryRow(q, email, pib).Scan(&value); err != nil {
			t.Fatal(err)
		}
		out.WriteString(value)
		out.WriteByte(0)
	}
	return out.String()
}

func TestApplyRollsBackAllPIBsOnNativeInsertConstraintFailure(t *testing.T) {
	f := newPreflightFixture(t, fixtureOptions{})
	ctx := context.Background()
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008", "100000016"}}
	plan, err := f.service.Preflight(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// Existing source data is intentionally allowed by NOT VALID; every newly
	// inserted target profile must still satisfy this native PostgreSQL check.
	if _, err := f.db.Exec(`ALTER TABLE managed_entrepreneurs ADD CONSTRAINT reject_first_copy CHECK (name <> 'First profile') NOT VALID`); err != nil {
		t.Fatal(err)
	}

	report, err := f.service.Apply(ctx, req, plan)
	var pqErr *pq.Error
	if err == nil || !errors.As(err, &pqErr) || pqErr.Code != "23514" {
		t.Fatalf("Apply error = %v, want underlying check-violation *pq.Error (SQLSTATE 23514)", err)
	}
	if report.Status != accountantcopy.StatusRolledBack || !report.RolledBack || report.Committed {
		t.Fatalf("report = %+v, want rolled-back report", report)
	}
	var targetRows int
	if err := f.db.QueryRow(`SELECT count(*) FROM managed_entrepreneurs WHERE accountant_id=(SELECT id FROM accountants WHERE email=$1)`, req.To).Scan(&targetRows); err != nil {
		t.Fatal(err)
	}
	if targetRows != 0 {
		t.Fatalf("native constraint failure left %d target profiles", targetRows)
	}
}

func TestApplyTxRevalidatesTargetConflict(t *testing.T) {
	f := newPreflightFixture(t, fixtureOptions{})
	ctx := context.Background()
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008"}}
	plan, err := f.service.Preflight(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO managed_entrepreneurs (id,accountant_id,name,pib,title,address,bank_account,mb,taxpayer_code,activity_code,created_at) VALUES ($1,(SELECT id FROM accountants WHERE email=$2),'late conflict',$3,'','','','','','','2026-01-01 00:00:00+00')`, uuid.New(), req.To, req.PIBs[0]); err != nil {
		t.Fatal(err)
	}
	before := f.snapshot(t)
	tx, err := f.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.service.ApplyTx(ctx, tx, req, plan)
	if !errors.Is(err, accountantcopy.ErrTargetPIBConflict) {
		_ = tx.Rollback()
		t.Fatalf("error = %v, want target conflict", err)
	}
	// ApplyTx owns no rollback. Close the transaction before using f.db because
	// the fixture deliberately permits only one open connection.
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	after := f.snapshot(t)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("target conflict partially changed fixture: before=%v after=%v", before, after)
	}
}

func TestApplyTxRollbackAfterEarlierInsertAndRejectsStaleSource(t *testing.T) {
	f := newPreflightFixture(t, fixtureOptions{})
	ctx := context.Background()
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008", "100000016"}}
	plan, err := f.service.Preflight(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE managed_entrepreneurs SET name='mutated' WHERE pib=$1`, req.PIBs[1]); err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ApplyTx(ctx, tx, req, plan); !errors.Is(err, accountantcopy.ErrStalePlan) {
		_ = tx.Rollback()
		t.Fatalf("error = %v, want stale plan", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM managed_entrepreneurs WHERE accountant_id=(SELECT id FROM accountants WHERE email=$1)`, req.To).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rollback left %d target profiles", n)
	}
}
