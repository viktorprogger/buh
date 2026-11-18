package importer

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/jung-kurt/gofpdf"
	_ "github.com/lib/pq"
	"github.com/skip2/go-qrcode"

	"buh/internal/entrepreneur"
	"buh/internal/sliprecord"
)

func TestExtractPurposeYearRequiresYearContext(t *testing.T) {
	tests := []struct {
		name    string
		purpose string
		want    int
	}{
		{name: "standalone latin context", purpose: "za 2027.", want: 2027},
		{name: "standalone cyrillic context", purpose: "за 2027.", want: 2027},
		{name: "latin year", purpose: "Porez na paušalni prihod za 2027.", want: 2027},
		{name: "cyrillic year", purpose: "Порез за 2027. годину", want: 2027},
		{name: "embedded cyrillic context", purpose: "иза 2027.", want: 0},
		{name: "embedded latin context", purpose: "iza 2027.", want: 0},
		{name: "no year context", purpose: "Slip A 1783473820717", want: 0},
		{name: "missing dot", purpose: "Porez za 2027", want: 0},
		{name: "multiple candidate years", purpose: "Порез за 2026. и за 2027.", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractPurposeYear(tt.purpose); got != tt.want {
				t.Fatalf("extractPurposeYear(%q) = %d, want %d", tt.purpose, got, tt.want)
			}
		})
	}
}

func TestResolveSlipYearUsesPurposeYearForRecognizedAdvance(t *testing.T) {
	tests := []struct {
		name         string
		decisionYear int
		purposeYear  int
		advance      bool
		want         int
	}{
		{name: "ordinary payment", decisionYear: 2026, purposeYear: 0, advance: false, want: 2026},
		{name: "recognized advance payment", decisionYear: 2026, purposeYear: 2027, advance: true, want: 2027},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveSlipYear(tt.decisionYear, tt.purposeYear, tt.advance); got != tt.want {
				t.Fatalf("resolveSlipYear(%d, %d, %t) = %d, want %d", tt.decisionYear, tt.purposeYear, tt.advance, got, tt.want)
			}
		})
	}
}

func TestMixedYearImportStoresAdvanceYearForManagedEntrepreneurAndUpserts(t *testing.T) {
	db := newImporterTestDB(t)
	ctx := context.Background()
	accountantID := uuid.New()
	managedID := uuid.New()
	_, err := db.ExecContext(ctx, `INSERT INTO managed_entrepreneurs
		(id, accountant_id, pib, name) VALUES ($1, $2, '112750251', 'Test')`, managedID, accountantID)
	if err != nil {
		t.Fatal(err)
	}

	pdf := mixedYearPDF(t)
	imp := New(entrepreneur.NewRepo(db), sliprecord.NewRepo(db), nil)
	first, _, err := imp.ProcessFileData(ctx, accountantID, "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertMixedYearResults(t, first, managedID, false)

	second, _, err := imp.ProcessFileData(ctx, accountantID, "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertMixedYearResults(t, second, managedID, true)
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM slip_records`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("upserted row count = %d, want 3", count)
	}
}

func TestMixedYearImportStoresAdvanceYearForStandaloneEntrepreneurUserAndUpserts(t *testing.T) {
	db := newImporterTestDB(t)
	ctx := context.Background()
	userID := uuid.New()
	imp := New(nil, sliprecord.NewRepo(db), nil)
	pdf := mixedYearPDF(t)
	first, err := imp.ProcessFileDataForEntrepreneurUser(ctx, userID, "112750251", "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertStandaloneMixedYearResults(t, first, userID, false)
	second, err := imp.ProcessFileDataForEntrepreneurUser(ctx, userID, "112750251", "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertStandaloneMixedYearResults(t, second, userID, true)
	assertSlipCount(t, db, ctx, 3)
}

func TestSingleYearImportKeepsDecisionYearForManagedEntrepreneur(t *testing.T) {
	db := newImporterTestDB(t)
	ctx := context.Background()
	accountantID, managedID := uuid.New(), uuid.New()
	_, err := db.ExecContext(ctx, `INSERT INTO managed_entrepreneurs
		(id, accountant_id, pib, name) VALUES ($1, $2, '112750251', 'Test')`, managedID, accountantID)
	if err != nil {
		t.Fatal(err)
	}
	imp := New(entrepreneur.NewRepo(db), sliprecord.NewRepo(db), nil)
	pdf := importerPDF(t, []string{"Порез за 2026.", "Допринос за 2026."})
	first, _, err := imp.ProcessFileData(ctx, accountantID, "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, first, managedID, uuid.Nil, 2026, false)
	second, _, err := imp.ProcessFileData(ctx, accountantID, "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, second, managedID, uuid.Nil, 2026, true)
	assertSlipCount(t, db, ctx, 2)
}

func TestSingleYearImportKeepsDecisionYearForStandaloneEntrepreneurUser(t *testing.T) {
	db := newImporterTestDB(t)
	ctx := context.Background()
	userID := uuid.New()
	imp := New(nil, sliprecord.NewRepo(db), nil)
	pdf := importerPDF(t, []string{"Порез за 2026.", "Допринос за 2026."})
	first, err := imp.ProcessFileDataForEntrepreneurUser(ctx, userID, "112750251", "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, first, uuid.Nil, userID, 2026, false)
	second, err := imp.ProcessFileDataForEntrepreneurUser(ctx, userID, "112750251", "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, second, uuid.Nil, userID, 2026, true)
	assertSlipCount(t, db, ctx, 2)
}

func TestUnrecognizedPurposeYearFallsBackForManagedEntrepreneur(t *testing.T) {
	db := newImporterTestDB(t)
	ctx := context.Background()
	accountantID, managedID := uuid.New(), uuid.New()
	_, err := db.ExecContext(ctx, `INSERT INTO managed_entrepreneurs
		(id, accountant_id, pib, name) VALUES ($1, $2, '112750251', 'Test')`, managedID, accountantID)
	if err != nil {
		t.Fatal(err)
	}
	imp := New(entrepreneur.NewRepo(db), sliprecord.NewRepo(db), nil)
	pdf := importerPDF(t, []string{"Порез за 2026.", "Непозната сврха"})
	first, _, err := imp.ProcessFileData(ctx, accountantID, "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, first, managedID, uuid.Nil, 2026, false)
	second, _, err := imp.ProcessFileData(ctx, accountantID, "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, second, managedID, uuid.Nil, 2026, true)
	assertSlipCount(t, db, ctx, 2)
}

func TestUnrecognizedPurposeYearFallsBackForStandaloneEntrepreneurUser(t *testing.T) {
	db := newImporterTestDB(t)
	ctx := context.Background()
	userID := uuid.New()
	imp := New(nil, sliprecord.NewRepo(db), nil)
	pdf := importerPDF(t, []string{"Порез за 2026.", "Непозната сврха"})
	first, err := imp.ProcessFileDataForEntrepreneurUser(ctx, userID, "112750251", "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, first, uuid.Nil, userID, 2026, false)
	second, err := imp.ProcessFileDataForEntrepreneurUser(ctx, userID, "112750251", "decision.pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	assertFallbackResults(t, second, uuid.Nil, userID, 2026, true)
	assertSlipCount(t, db, ctx, 2)
}

func newImporterTestDB(t *testing.T) *sql.DB {
	t.Helper()
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for importer database tests")
	}
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	for _, ddl := range []string{
		`CREATE TEMP TABLE managed_entrepreneurs (
			id UUID PRIMARY KEY, name TEXT NOT NULL, pib TEXT NOT NULL, accountant_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(), title TEXT NOT NULL DEFAULT '', address TEXT NOT NULL DEFAULT '',
			bank_account TEXT NOT NULL DEFAULT '', mb TEXT NOT NULL DEFAULT '', entrepreneur_user_id UUID,
			paired_at TIMESTAMPTZ, taxpayer_code TEXT NOT NULL DEFAULT '', activity_code TEXT NOT NULL DEFAULT '')`,
		`CREATE TEMP TABLE slip_records (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(), managed_entrepreneur_id UUID, entrepreneur_user_id UUID,
			payment_code TEXT NOT NULL, amount TEXT NOT NULL, currency TEXT NOT NULL, purpose TEXT NOT NULL,
			payee_account TEXT NOT NULL, reference TEXT NOT NULL, payee TEXT NOT NULL, payer TEXT NOT NULL,
			year INT NOT NULL, advance BOOLEAN NOT NULL, generated_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func mixedYearPDF(t *testing.T) []byte {
	return importerPDF(t, []string{"Порез за 2026.", "Допринос за 2026.", "Аванс за 2027."})
}

func importerPDF(t *testing.T, purposes []string) []byte {
	t.Helper()
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("could not determine importer test working directory: %v", err)
	}
	if !filepath.IsAbs(workingDir) {
		workingDir = string(filepath.Separator) + workingDir
	}
	fontCandidates := []string{
		filepath.Join(workingDir, "..", "pdffonts", "DejaVuSans.ttf"),
		filepath.Join(workingDir, "internal", "pdffonts", "DejaVuSans.ttf"),
	}
	var font string
	for _, candidate := range fontCandidates {
		if _, err := os.Stat(candidate); err == nil {
			font = candidate
			break
		}
	}
	if font == "" {
		t.Fatalf("repository PDF font is unavailable; checked %q and %q", fontCandidates[0], fontCandidates[1])
	}
	if !filepath.IsAbs(font) {
		font = string(filepath.Separator) + font
	}
	codes := make([]string, len(purposes))
	for i, purpose := range purposes {
		codes[i] = "K:PR|V:01|C:1|R:840000071112284332|N:Tax|I:RSD1000,00|SF:253|S:" + purpose + "|RO:" + string(rune('7'+i)) + "|P:Test"
	}
	pdf := gofpdf.New("P", "mm", "A4", "")
	pdf.SetFontLocation(filepath.Dir(font))
	pdf.AddUTF8Font("DejaVu", "", filepath.Base(font))
	pdf.AddPage()
	pdf.SetFont("DejaVu", "", 14)
	pdf.Cell(0, 10, "ПИБ: 112750251")
	for i, code := range codes {
		png, err := qrcode.Encode(code, qrcode.Medium, 500)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(t.TempDir(), string(rune('a'+i))+".png")
		if err := os.WriteFile(name, png, 0600); err != nil {
			t.Fatal(err)
		}
		pdf.Image(name, float64(10+i*65), 30, 55, 55, false, "", 0, "")
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func assertSlipCount(t *testing.T, db *sql.DB, ctx context.Context, want int) {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM slip_records`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("upserted row count = %d, want %d", count, want)
	}
}

func assertFallbackResults(t *testing.T, got []SlipResult, managedID, userID uuid.UUID, wantYear int, repeat bool) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("fallback result count = %d, want 2", len(got))
	}
	for _, r := range got {
		if managedID != uuid.Nil {
			if r.Slip.ManagedEntrepreneurID != managedID || r.Slip.EntrepreneurUserID != nil {
				t.Fatalf("wrong managed ownership: %+v", r.Slip)
			}
		} else if r.Slip.ManagedEntrepreneurID != uuid.Nil || r.Slip.EntrepreneurUserID == nil || *r.Slip.EntrepreneurUserID != userID {
			t.Fatalf("wrong standalone ownership: %+v", r.Slip)
		}
		if r.Slip.Year != wantYear || r.Slip.Advance {
			t.Errorf("purpose %q advance=%v year=%d, want advance=false year=%d", r.Slip.Purpose, r.Slip.Advance, r.Slip.Year, wantYear)
		}
		if repeat && r.Status != StatusUnchanged {
			t.Errorf("repeat status = %q, want unchanged", r.Status)
		}
	}
}

func assertMixedYearResults(t *testing.T, got []SlipResult, managedID uuid.UUID, repeat bool) {
	t.Helper()
	if len(got) != 3 {
		t.Fatalf("managed result count = %d, want 3", len(got))
	}
	advances := 0
	for _, r := range got {
		if r.Slip.ManagedEntrepreneurID != managedID || r.Slip.EntrepreneurUserID != nil {
			t.Fatalf("wrong managed ownership: %+v", r.Slip)
		}
		want := 2026
		if r.Slip.Advance {
			advances++
			want = 2027
		}
		if r.Slip.Year != want {
			t.Errorf("purpose %q advance=%v year=%d, want %d", r.Slip.Purpose, r.Slip.Advance, r.Slip.Year, want)
		}
		if repeat && r.Status != StatusUnchanged {
			t.Errorf("repeat status = %q, want unchanged", r.Status)
		}
	}
	if advances != 1 {
		t.Errorf("advance result count = %d, want 1", advances)
	}
}

func assertStandaloneMixedYearResults(t *testing.T, got []SlipResult, userID uuid.UUID, repeat bool) {
	t.Helper()
	if len(got) != 3 {
		t.Fatalf("standalone result count = %d, want 3", len(got))
	}
	advances := 0
	for _, r := range got {
		if r.Slip.ManagedEntrepreneurID != uuid.Nil || r.Slip.EntrepreneurUserID == nil || *r.Slip.EntrepreneurUserID != userID {
			t.Fatalf("wrong standalone ownership: %+v", r.Slip)
		}
		want := 2026
		if r.Slip.Advance {
			advances++
			want = 2027
		}
		if r.Slip.Year != want {
			t.Errorf("purpose %q advance=%v year=%d, want %d", r.Slip.Purpose, r.Slip.Advance, r.Slip.Year, want)
		}
		if repeat && r.Status != StatusUnchanged {
			t.Errorf("repeat status = %q, want unchanged", r.Status)
		}
	}
	if advances != 1 {
		t.Errorf("advance result count = %d, want 1", advances)
	}
}
