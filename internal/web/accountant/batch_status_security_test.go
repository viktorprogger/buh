package accountant

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"html/template"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"buh/internal/auth"
	"buh/internal/uploadqueue"
	"buh/internal/web/shared"
)

// TestHandleBatchStatusDoesNotExposeAnotherAccountantBatch is deliberately an
// HTTP-level test: the response must not depend on the batch summary contents.
func TestHandleBatchStatusDoesNotExposeAnotherAccountantBatch(t *testing.T) {
	ownerID := uuid.New()
	otherID := uuid.New()
	batchID := uuid.New()

	t.Run("same owner can view status", func(t *testing.T) {
		w := requestBatchStatus(t, ownerID, ownerID, batchID)
		if w.Code != http.StatusOK {
			t.Fatalf("owner got status %d, want %d", w.Code, http.StatusOK)
		}
	})
	t.Run("different owner gets not found", func(t *testing.T) {
		w := requestBatchStatus(t, ownerID, otherID, batchID)
		if w.Code != http.StatusNotFound {
			t.Fatalf("wrong accountant got status %d, want %d", w.Code, http.StatusNotFound)
		}
		if strings.Contains(w.Body.String(), "batch") {
			t.Fatal("wrong accountant received the batch response")
		}
	})
}

func requestBatchStatus(t *testing.T, ownerID, sessionID, batchID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()
	db := openBatchStatusTestDB(t, ownerID)
	queue := uploadqueue.NewRepo(db)
	sessions := auth.NewSessionManager(
		[]byte("test-hash-key-32-bytes-xxxxxxxxx"),
		[]byte("test-blck-key-32-bytes-xxxxxxxxx"),
	)
	errPage := template.Must(template.New("error").Parse("error"))
	h := NewHandler(sessions, nil, nil, nil, nil, nil, nil, queue, nil, nil, nil,
		shared.Templates{ErrPage: errPage, UploadBatch: template.Must(template.New("batch").Parse("batch"))})

	r := httptest.NewRequest(http.MethodGet, "/a/import/batches/"+batchID.String(), nil)
	r.SetPathValue("id", batchID.String())
	cookieResponse := httptest.NewRecorder()
	if err := sessions.Set(cookieResponse, auth.Session{UserType: auth.UserTypeAccountant, UserID: sessionID.String()}); err != nil {
		t.Fatal(err)
	}
	r.AddCookie(cookieResponse.Result().Cookies()[0])
	w := httptest.NewRecorder()
	h.handleBatchStatus(w, r)
	return w
}

type batchStatusDriver struct{ ownerID uuid.UUID }
type batchStatusConn struct{ ownerID uuid.UUID }
type batchStatusRows struct {
	columns []string
	values  [][]driver.Value
	pos     int
}

var registerBatchStatusDriver sync.Once

func openBatchStatusTestDB(t *testing.T, ownerID uuid.UUID) *sql.DB {
	t.Helper()
	registerBatchStatusDriver.Do(func() { sql.Register("buh_batch_status_test", batchStatusDriver{ownerID: ownerID}) })
	db, err := sql.Open("buh_batch_status_test", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func (d batchStatusDriver) Open(string) (driver.Conn, error) {
	return batchStatusConn{ownerID: d.ownerID}, nil
}
func (c batchStatusConn) Close() error                        { return nil }
func (c batchStatusConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c batchStatusConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c batchStatusConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "accountant_id"):
		if len(args) > 1 && args[1].Value != c.ownerID.String() {
			return &batchStatusRows{columns: []string{"accountant_id"}}, nil
		}
		return &batchStatusRows{columns: []string{"accountant_id"}, values: [][]driver.Value{{c.ownerID.String()}}}, nil
	case strings.Contains(query, "count(*)"):
		return &batchStatusRows{columns: []string{"count"}, values: [][]driver.Value{{int64(0)}}}, nil
	default:
		return &batchStatusRows{columns: []string{"value"}}, nil
	}
}
func (r *batchStatusRows) Columns() []string { return r.columns }
func (r *batchStatusRows) Close() error      { return nil }
func (r *batchStatusRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.values) {
		return io.EOF
	}
	copy(dest, r.values[r.pos])
	r.pos++
	return nil
}
