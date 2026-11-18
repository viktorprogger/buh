package main

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
)

const advanceRepairID = "00000000-0000-0000-0000-000000000049"

func TestAdvanceSlipYearRepairMigrationContract(t *testing.T) {
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for migration tests")
	}
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	for _, ddl := range []string{
		`CREATE TEMP TABLE managed_entrepreneurs (id UUID PRIMARY KEY)`,
		`CREATE TEMP TABLE entrepreneur_users (id UUID PRIMARY KEY)`,
		`CREATE TEMP TABLE slip_records (
			id UUID PRIMARY KEY, managed_entrepreneur_id UUID, entrepreneur_user_id UUID,
			purpose TEXT NOT NULL, year INT NOT NULL, advance BOOLEAN NOT NULL,
			CONSTRAINT slip_records_owner_xor CHECK (
				(managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR
				(managed_entrepreneur_id IS NULL AND entrepreneur_user_id IS NOT NULL)
			))`,
		`CREATE UNIQUE INDEX slip_records_user_purpose_uniq
			ON slip_records (entrepreneur_user_id, purpose, year, advance)
			WHERE entrepreneur_user_id IS NOT NULL`,
		`CREATE TEMP TABLE app_updates (id UUID PRIMARY KEY, title_sr TEXT NOT NULL, body_sr TEXT NOT NULL,
			title_en TEXT NOT NULL, body_en TEXT NOT NULL, title_ru TEXT NOT NULL, body_ru TEXT NOT NULL,
			published_at TIMESTAMPTZ NOT NULL)`,
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}

	managed := uuid.New()
	managedProtected := uuid.New()
	// Reuse an ID across namespaces to prove eligibility is owner-column-specific.
	user := managedProtected
	userProtected := uuid.New()
	for _, id := range []uuid.UUID{managed, managedProtected} {
		if _, err = db.ExecContext(ctx, `INSERT INTO managed_entrepreneurs VALUES ($1)`, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []uuid.UUID{user, userProtected} {
		if _, err = db.ExecContext(ctx, `INSERT INTO entrepreneur_users VALUES ($1)`, id); err != nil {
			t.Fatal(err)
		}
	}
	insert := `INSERT INTO slip_records (id, managed_entrepreneur_id, entrepreneur_user_id, purpose, year, advance) VALUES ($1,$2,$3,$4,$5,$6)`
	rows := []struct {
		purpose               string
		id, managedID, userID uuid.UUID
		year                  int
		advance               bool
	}{
		{"m1 za 2027.", uuid.New(), managed, uuid.Nil, 2026, true},
		{"m2 за 2027.", uuid.New(), managed, uuid.Nil, 2026, true},
		{"regular", uuid.New(), managed, uuid.Nil, 2026, false},
		{"regular-2027", uuid.New(), managed, uuid.Nil, 2027, false},
		{"ordinary за 2026.", uuid.New(), managed, uuid.Nil, 2026, true},
		{"ambiguous за 2026. и за 2027.", uuid.New(), managed, uuid.Nil, 2026, true},
		{"incomplete за 2027", uuid.New(), managed, uuid.Nil, 2026, true},
		{"protected за 2027.", uuid.New(), managedProtected, uuid.Nil, 2026, true},
		{"protected-2027", uuid.New(), managedProtected, uuid.Nil, 2027, true},
		{"u1 za 2027.", uuid.New(), uuid.Nil, user, 2026, true},
		{"u2 за 2027.", uuid.New(), uuid.Nil, user, 2026, true},
		{"regular", uuid.New(), uuid.Nil, user, 2026, false},
		{"regular-2027", uuid.New(), uuid.Nil, user, 2027, false},
		{"ordinary за 2026.", uuid.New(), uuid.Nil, user, 2026, true},
		{"protected за 2027.", uuid.New(), uuid.Nil, userProtected, 2026, true},
		{"protected-2027", uuid.New(), uuid.Nil, userProtected, 2027, true},
		// Similar purpose text in the other ownership namespace must not qualify this owner.
		{"u1 za 2027.", uuid.New(), managed, uuid.Nil, 2026, true},
		{"m1 za 2027.", uuid.New(), uuid.Nil, user, 2026, true},
	}
	for _, r := range rows {
		if _, err := db.ExecContext(ctx, insert, r.id, nullUUID(r.managedID), nullUUID(r.userID), r.purpose, r.year, r.advance); err != nil {
			t.Fatal(err)
		}
	}

	// The fixture models the production XOR contract, rather than allowing an
	// invalid two-owner row to make the migration appear to pass.
	if _, err := db.ExecContext(ctx, insert, uuid.New(), managed, user, "invalid", 2026, true); err == nil {
		t.Fatal("owner XOR constraint accepted a row with two owners")
	}

	sqlBytes, err := os.ReadFile("db/migrations/048_repair_advance_slip_year.sql")
	if err != nil {
		t.Fatalf("approved repair migration is missing: %v", err)
	}
	migrationSQL := string(sqlBytes)
	if err := execMigrationInTx(ctx, db, migrationSQL); err != nil {
		t.Fatalf("repair migration: %v", err)
	}
	assertMigrationYears(t, db, managed, user, managedProtected, userProtected)
	assertUpdateContract(t, db)
	before := migrationSnapshot(t, db)
	if err := execMigrationInTx(ctx, db, migrationSQL); err != nil {
		t.Fatalf("rerun repair migration: %v", err)
	}
	if got := migrationSnapshot(t, db); got != before {
		t.Fatalf("rerun changed slips or app_updates: before %s after %s", before, got)
	}

	// A failure after both repair statements must roll back their changes and
	// the app update. The trigger is temporary and exists only in this test.
	rollbackOwner := uuid.New()
	if _, err := db.ExecContext(ctx, `INSERT INTO managed_entrepreneurs VALUES ($1)`, rollbackOwner); err != nil {
		t.Fatal(err)
	}
	rollbackID := uuid.New()
	if _, err := db.ExecContext(ctx, insert, rollbackID, rollbackOwner, nil, "rollback-candidate", 2026, true); err != nil {
		t.Fatal(err)
	}
	rollbackBefore := migrationSnapshot(t, db)
	if _, err := db.ExecContext(ctx, `CREATE FUNCTION pg_temp.fail_advance_repair_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced migration failure'; END $$;
CREATE TRIGGER fail_advance_repair_update BEFORE INSERT ON app_updates FOR EACH ROW EXECUTE FUNCTION pg_temp.fail_advance_repair_update()`); err != nil {
		t.Fatal(err)
	}
	if err := execMigrationInTx(ctx, db, migrationSQL); err == nil {
		t.Fatal("migration unexpectedly succeeded with failure trigger")
	}
	if got := migrationSnapshot(t, db); got != rollbackBefore {
		t.Fatalf("failed migration was not rolled back: before %s after %s", rollbackBefore, got)
	}
	var year int
	if err := db.QueryRowContext(ctx, `SELECT year FROM slip_records WHERE id = $1`, rollbackID).Scan(&year); err != nil {
		t.Fatal(err)
	}
	if year != 2026 {
		t.Fatalf("rollback candidate year=%d, want 2026", year)
	}
	if _, err := db.ExecContext(ctx, `DROP TRIGGER fail_advance_repair_update ON app_updates`); err != nil {
		t.Fatal(err)
	}
}

func execMigrationInTx(ctx context.Context, db *sql.DB, migrationSQL string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, migrationSQL); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return err
	}
	return nil
}

func nullUUID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

func assertMigrationYears(t *testing.T, db *sql.DB, managed, user, managedProtected, userProtected uuid.UUID) {
	t.Helper()
	checks := []struct {
		owner           uuid.UUID
		column, purpose string
		want            int
	}{
		{managed, "managed_entrepreneur_id", "m1 za 2027.", 2027}, {managed, "managed_entrepreneur_id", "m2 за 2027.", 2027},
		{managed, "managed_entrepreneur_id", "regular", 2026}, {managed, "managed_entrepreneur_id", "regular-2027", 2027},
		{managed, "managed_entrepreneur_id", "ordinary за 2026.", 2026},
		{managed, "managed_entrepreneur_id", "ambiguous за 2026. и за 2027.", 2026},
		{managed, "managed_entrepreneur_id", "incomplete за 2027", 2026},
		{managed, "managed_entrepreneur_id", "u1 za 2027.", 2027},
		{managedProtected, "managed_entrepreneur_id", "protected за 2027.", 2026},
		{managedProtected, "managed_entrepreneur_id", "protected-2027", 2027},
		{user, "entrepreneur_user_id", "u1 za 2027.", 2027}, {user, "entrepreneur_user_id", "u2 за 2027.", 2027},
		{user, "entrepreneur_user_id", "regular", 2026}, {user, "entrepreneur_user_id", "regular-2027", 2027},
		{user, "entrepreneur_user_id", "ordinary за 2026.", 2026},
		{user, "entrepreneur_user_id", "m1 za 2027.", 2027},
		{userProtected, "entrepreneur_user_id", "protected за 2027.", 2026},
		{userProtected, "entrepreneur_user_id", "protected-2027", 2027},
	}
	for _, c := range checks {
		var got int
		q := `SELECT year FROM slip_records WHERE ` + c.column + ` = $1 AND purpose = $2`
		if err := db.QueryRow(q, c.owner, c.purpose).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s/%s year=%d, want %d", c.column, c.purpose, got, c.want)
		}
	}
}

func assertUpdateContract(t *testing.T, db *sql.DB) {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_updates`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("app_updates rows=%d, want exactly one", count)
	}
	var id, titleSR, bodySR, titleEN, bodyEN, titleRU, bodyRU string
	var published time.Time
	if err := db.QueryRow(`SELECT id::text, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at FROM app_updates`).Scan(&id, &titleSR, &bodySR, &titleEN, &bodyEN, &titleRU, &bodyRU, &published); err != nil {
		t.Fatal(err)
	}
	wantPublished := time.Date(2026, time.November, 15, 0, 0, 0, 0, time.UTC)
	if id != advanceRepairID || !published.Equal(wantPublished) {
		t.Fatalf("unexpected update identity/time: id=%s published_at=%s", id, published.Format(time.RFC3339Nano))
	}
	for language, fields := range map[string][2]string{
		"sr": {titleSR, bodySR}, "en": {titleEN, bodyEN}, "ru": {titleRU, bodyRU},
	} {
		if strings.TrimSpace(fields[0]) == "" || len([]rune(fields[1])) < 80 {
			t.Fatalf("%s update is not detailed/non-empty", language)
		}
	}
	if !strings.Contains(strings.ToLower(bodyEN), "issue") || !strings.Contains(strings.ToLower(bodyEN), "corrected") ||
		!strings.Contains(strings.ToLower(bodySR), "грешк") || !strings.Contains(strings.ToLower(bodySR), "исправ") ||
		!strings.Contains(strings.ToLower(bodyRU), "ошибк") || !strings.Contains(strings.ToLower(bodyRU), "исправ") {
		t.Fatal("localized update content does not describe the defect and correction")
	}
}

func migrationSnapshot(t *testing.T, db *sql.DB) string {
	t.Helper()
	var snapshot string
	if err := db.QueryRow(`SELECT COALESCE((SELECT string_agg(id::text || ':' || COALESCE(managed_entrepreneur_id::text, '') || ':' || COALESCE(entrepreneur_user_id::text, '') || ':' || purpose || ':' || year::text || ':' || advance::text, ',' ORDER BY id) FROM slip_records), '') || '|' || COALESCE((SELECT string_agg(id::text || ':' || title_sr || ':' || body_sr || ':' || title_en || ':' || body_en || ':' || title_ru || ':' || body_ru || ':' || published_at::text, ',' ORDER BY id) FROM app_updates), '')`).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}
