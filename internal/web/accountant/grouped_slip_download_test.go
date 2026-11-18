package accountant

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"

	acctcore "buh/internal/accountant"
	"buh/internal/auth"
	"buh/internal/entrepreneur"
	"buh/internal/sliprecord"
	"buh/internal/web/shared"
)

type groupedDownloadFixture struct {
	h              *Handler
	accountantID   uuid.UUID
	entrepreneurID uuid.UUID
	db             *sql.DB
}

func newGroupedDownloadFixture(t *testing.T, withSlips bool) groupedDownloadFixture {
	t.Helper()
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for repository-backed grouped download tests")
	}
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for _, ddl := range []string{
		`CREATE TEMP TABLE managed_entrepreneurs (
			id UUID PRIMARY KEY, name TEXT NOT NULL, pib TEXT NOT NULL, accountant_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL, title TEXT NOT NULL, address TEXT NOT NULL,
			bank_account TEXT NOT NULL, mb TEXT NOT NULL, entrepreneur_user_id UUID,
			paired_at TIMESTAMPTZ, taxpayer_code TEXT NOT NULL, activity_code TEXT NOT NULL
		)`,
		`CREATE TEMP TABLE slip_records (
			id UUID PRIMARY KEY, managed_entrepreneur_id UUID, entrepreneur_user_id UUID,
			payment_code TEXT NOT NULL, amount TEXT NOT NULL, currency TEXT NOT NULL,
			purpose TEXT NOT NULL, payee_account TEXT NOT NULL, reference TEXT NOT NULL,
			payee TEXT NOT NULL, payer TEXT NOT NULL, year INT NOT NULL, advance BOOLEAN NOT NULL,
			generated_at TIMESTAMPTZ NOT NULL
		)`,
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("create fixture table: %v", err)
		}
	}

	accountantID := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	entrepreneurID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	now := time.Now().UTC()
	_, err = db.ExecContext(ctx, `INSERT INTO managed_entrepreneurs
		(id, name, pib, accountant_id, created_at, title, address, bank_account, mb, taxpayer_code, activity_code)
		VALUES ($1, $2, $3, $4, $5, '', '', '', '', '', '')`,
		entrepreneurID, "Test Entrepreneur", "100000001", accountantID, now)
	if err != nil {
		t.Fatal(err)
	}
	if withSlips {
		year := now.Year()
		rows := []struct {
			purpose string
			advance bool
			year    int
			at      time.Time
		}{
			{"current tax", false, year, now.Add(3 * time.Second)},
			{"current contribution", false, year, now.Add(2 * time.Second)},
			{"advance tax", true, year, now.Add(1 * time.Second)},
			{"other year", false, year - 1, now},
			{"other advance", true, year - 1, now.Add(-1 * time.Second)},
		}
		for i, row := range rows {
			_, err := db.ExecContext(ctx, `INSERT INTO slip_records
				(id, managed_entrepreneur_id, payment_code, amount, currency, purpose, payee_account,
				reference, payee, payer, year, advance, generated_at)
				VALUES ($1, $2, '253', '5000.00', 'RSD', $3, '840355353184320', '97',
				'Tax Authority', 'Payer', $4, $5, $6)`,
				uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+10)), entrepreneurID,
				row.purpose, row.year, row.advance, row.at)
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	sessions := auth.NewSessionManager([]byte("test-hash-key-32-bytes-xxxxxxxxx"), []byte("test-blck-key-32-bytes-xxxxxxxxx"))
	h := NewHandler(sessions, (*acctcore.Repo)(nil), entrepreneur.NewRepo(db), sliprecord.NewRepo(db), nil, nil, nil, nil, nil, nil, nil, shared.Templates{})
	return groupedDownloadFixture{h: h, accountantID: accountantID, entrepreneurID: entrepreneurID, db: db}
}

func (f groupedDownloadFixture) handler(t *testing.T, accountantID uuid.UUID) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /entrepreneurs/{entrepreneurID}/slips/download", f.h.handleGroupedSlipDownload)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accountantID != uuid.Nil {
			cookieResponse := httptest.NewRecorder()
			if err := f.h.sessions.Set(cookieResponse, auth.Session{UserType: auth.UserTypeAccountant, UserID: accountantID.String()}); err != nil {
				t.Fatal(err)
			}
			r.AddCookie(cookieResponse.Result().Cookies()[0])
		}
		mux.ServeHTTP(w, r)
	})
}

func TestGroupedSlipDownloadCurrentReturnsOnlyCurrentNonAdvanceZIP(t *testing.T) {
	f := newGroupedDownloadFixture(t, true)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/entrepreneurs/"+f.entrepreneurID.String()+"/slips/download?type=current", nil)
	f.handler(t, f.accountantID).ServeHTTP(w, r)
	assertGroupedZIP(t, w, 2, []string{
		shared.SlipFilename("Test Entrepreneur", "Payer", "current tax"),
		shared.SlipFilename("Test Entrepreneur", "Payer", "current contribution"),
	})
}

func TestGroupedSlipDownloadAdvanceIsExclusive(t *testing.T) {
	f := newGroupedDownloadFixture(t, true)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/entrepreneurs/"+f.entrepreneurID.String()+"/slips/download?type=advance", nil)
	f.handler(t, f.accountantID).ServeHTTP(w, r)
	assertGroupedZIP(t, w, 1, []string{shared.SlipFilename("Test Entrepreneur", "Payer", "advance tax")})
}

func assertGroupedZIP(t *testing.T, w *httptest.ResponseRecorder, wantCount int, wantNames []string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("grouped download status = %d, want %d; body=%s", w.Code, http.StatusOK, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/zip") {
		t.Fatalf("content type = %q, want application/zip", got)
	}
	if got := w.Header().Get(GroupedSlipCountHeader); got != fmt.Sprint(wantCount) {
		t.Fatalf("%s = %q, want %d", GroupedSlipCountHeader, got, wantCount)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("open grouped archive: %v", err)
	}
	if len(zr.File) != wantCount {
		t.Fatalf("archive entries = %d, want %d", len(zr.File), wantCount)
	}
	for i, name := range wantNames {
		if zr.File[i].Name != name {
			t.Errorf("archive entry %d = %q, want %q", i, zr.File[i].Name, name)
		}
		f, err := zr.File[i].Open()
		if err != nil {
			t.Fatal(err)
		}
		prefix := make([]byte, 4)
		_, readErr := io.ReadFull(f, prefix)
		_ = f.Close()
		if readErr != nil || string(prefix) != "%PDF" {
			t.Errorf("archive entry %q is not a PDF", name)
		}
	}
}

func TestGroupedSlipDownloadMissingIsStableJSONNotZIP(t *testing.T) {
	f := newGroupedDownloadFixture(t, false)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/entrepreneurs/"+f.entrepreneurID.String()+"/slips/download?type=current", nil)
	f.handler(t, f.accountantID).ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want %d; body=%s", w.Code, http.StatusNotFound, w.Body.String())
	}
	assertGroupedResult(t, w, groupedSlipResultMissing)
}

func TestGroupedSlipDownloadNilDependencyIsBadRequest(t *testing.T) {
	f := newGroupedDownloadFixture(t, true)
	f.h.slips = nil

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/entrepreneurs/"+f.entrepreneurID.String()+"/slips/download?type=current", nil)
	f.handler(t, f.accountantID).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("nil dependency status = %d, want %d; body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
	assertGroupedResult(t, w, groupedSlipResultError)
}

func TestGroupedSlipDownloadRepositoryListFailureIsInternalServerError(t *testing.T) {
	f := newGroupedDownloadFixture(t, true)
	brokenDB, err := sql.Open("postgres", os.Getenv("BUH_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	brokenDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = brokenDB.Close() })
	f.h.slips = sliprecord.NewRepo(brokenDB)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/entrepreneurs/"+f.entrepreneurID.String()+"/slips/download?type=current", nil)
	f.handler(t, f.accountantID).ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("repository list status = %d, want %d; body=%s", w.Code, http.StatusInternalServerError, w.Body.String())
	}
	assertGroupedResult(t, w, groupedSlipResultError)
}

func TestGroupedSlipDownloadRejectsMalformedUnknownWrongOwnerAndUnauthenticated(t *testing.T) {
	f := newGroupedDownloadFixture(t, true)
	tests := []struct {
		name, path string
		auth       uuid.UUID
		status     int
	}{
		{"malformed type", "/entrepreneurs/" + f.entrepreneurID.String() + "/slips/download?type=unknown", uuid.New(), http.StatusBadRequest},
		{"malformed entrepreneur", "/entrepreneurs/not-an-id/slips/download?type=current", f.accountantID, http.StatusBadRequest},
		{"unknown entrepreneur", "/entrepreneurs/00000000-0000-0000-0000-000000000099/slips/download?type=current", f.accountantID, http.StatusBadRequest},
		{"wrong owner", "/entrepreneurs/" + f.entrepreneurID.String() + "/slips/download?type=current", uuid.MustParse("00000000-0000-0000-0000-000000000003"), http.StatusBadRequest},
		{"unauthenticated", "/entrepreneurs/" + f.entrepreneurID.String() + "/slips/download?type=current", uuid.Nil, http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			f.handler(t, tc.auth).ServeHTTP(w, httptest.NewRequest(http.MethodPost, tc.path, nil))
			if w.Code == http.StatusOK || strings.HasPrefix(w.Header().Get("Content-Type"), "application/zip") {
				t.Fatalf("unsafe successful ZIP response: status=%d content-type=%q", w.Code, w.Header().Get("Content-Type"))
			}
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, tc.status, w.Body.String())
			}
			assertGroupedResult(t, w, groupedSlipResultError)
		})
	}
}

func TestGroupedSlipDownloadRepositoryLookupFailureIsInternalServerError(t *testing.T) {
	f := newGroupedDownloadFixture(t, true)
	brokenDB, err := sql.Open("postgres", os.Getenv("BUH_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	brokenDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = brokenDB.Close() })
	f.h.entrepreneurs = entrepreneur.NewRepo(brokenDB)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/entrepreneurs/"+f.entrepreneurID.String()+"/slips/download?type=current", nil)
	f.handler(t, f.accountantID).ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("repository lookup status = %d, want %d; body=%s", w.Code, http.StatusInternalServerError, w.Body.String())
	}
	assertGroupedResult(t, w, groupedSlipResultError)
}

func assertGroupedResult(t *testing.T, w *httptest.ResponseRecorder, wantCode string) {
	t.Helper()
	if strings.HasPrefix(w.Header().Get("Content-Type"), "application/zip") {
		t.Fatalf("got ZIP for result %q", wantCode)
	}
	var result struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode grouped result: %v; body=%s", err, w.Body.String())
	}
	if result.Code != wantCode {
		t.Fatalf("result code = %q, want %q", result.Code, wantCode)
	}
}
