package cmd

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"buh/internal/accountantcopy"
	_ "github.com/lib/pq"
	"github.com/spf13/cobra"
)

func TestAccountantPausalCopyCommandContract(t *testing.T) {
	cmd := newAccountantPausalCopyCommand()
	if cmd.Use != "accountant-pausal-copy" {
		t.Fatalf("Use = %q, want accountant-pausal-copy", cmd.Use)
	}
	for _, name := range []string{"from", "to", "pibs-file"} {
		flag := cmd.Flags().Lookup(name)
		if flag == nil {
			t.Fatalf("missing required flag --%s", name)
		}
		if flag.Annotations == nil || len(flag.Annotations[cobra.BashCompOneRequiredFlag]) == 0 {
			t.Errorf("--%s is not marked required", name)
		}
	}
	dryRun := cmd.Flags().Lookup("dry-run")
	if dryRun == nil || dryRun.Value.Type() != "bool" {
		t.Fatalf("--dry-run is not an optional bool flag")
	}
	if cmd.Flags().Lookup("apply") != nil {
		t.Fatal("command must not expose an --apply flag")
	}
}

var accountantCopyTestTableID uint64

type commandCopyService struct {
	applied, preflight bool
	beginCalls         int
	txIsolation        string
	fail               error
	preflightErr       error
	preflightReq       accountantcopy.Request
	output             *strings.Builder
	sentinelTable      string
}

func (s *commandCopyService) Preflight(_ context.Context, req accountantcopy.Request) (accountantcopy.Plan, error) {
	s.preflight = true
	s.preflightReq = req
	if s.preflightErr != nil {
		return accountantcopy.Plan{}, s.preflightErr
	}
	return accountantcopy.Plan{From: "from@example.test", To: "to@example.test", PairingCleared: true}, nil
}
func (s *commandCopyService) Apply(context.Context, accountantcopy.Request, accountantcopy.Plan) (accountantcopy.Report, error) {
	return accountantcopy.Report{}, errors.New("unexpected Apply")
}
func (s *commandCopyService) ApplyTx(ctx context.Context, tx *sql.Tx, req accountantcopy.Request, plan accountantcopy.Plan) (accountantcopy.Report, error) {
	s.applied = true
	if s.output == nil || !strings.Contains(s.output.String(), "Accountant copy plan") {
		return accountantcopy.Report{}, errors.New("ApplyTx called before plan output")
	}
	if err := tx.QueryRowContext(ctx, `SHOW transaction_isolation`).Scan(&s.txIsolation); err != nil {
		return accountantcopy.Report{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO `+s.sentinelTable+` (applied) VALUES (true)`); err != nil {
		return accountantcopy.Report{}, err
	}
	r := accountantcopy.Report{From: plan.From, To: plan.To, Items: plan.Items, PairingCleared: true, Status: accountantcopy.StatusPlanned}
	if s.fail != nil {
		return r, s.fail
	}
	return r, nil
}

func runCommandWithFakeService(t *testing.T, dry, fail bool) (*commandCopyService, string, error) {
	return runCommandWithFakeServiceOptions(t, dry, fail, false)
}

func runCommandWithFakeServiceOptions(t *testing.T, dry, fail, commitFail bool) (*commandCopyService, string, error) {
	return runCommandWithFakeServiceInput(t, dry, fail, commitFail, "100000008\n", nil)
}

func runCommandWithFakeServiceInput(t *testing.T, dry, fail, commitFail bool, input string, preflightErr error) (*commandCopyService, string, error) {
	t.Helper()
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for command transaction tests")
	}
	t.Setenv("BUH_DATABASE_URL", url)
	file := t.TempDir() + "/pibs"
	if err := os.WriteFile(file, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	observer, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	observer.SetMaxOpenConns(1)
	if err := observer.Ping(); err != nil {
		observer.Close()
		t.Fatal(err)
	}
	table := fmt.Sprintf("accountant_copy_sentinel_%x_%x", time.Now().UnixNano(), atomic.AddUint64(&accountantCopyTestTableID, 1))
	if _, err := observer.Exec(`CREATE TABLE ` + table + ` (applied BOOLEAN NOT NULL)`); err != nil {
		observer.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := observer.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			t.Errorf("drop observer table: %v", err)
		}
		if err := observer.Close(); err != nil {
			t.Errorf("close observer database: %v", err)
		}
	})

	worker, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	worker.SetMaxOpenConns(1)
	if err := worker.Ping(); err != nil {
		t.Fatal(err)
	}
	if commitFail {
		if _, err := worker.Exec(`CREATE TEMP TABLE accountant_copy_commit_parent (id UUID PRIMARY KEY)`); err != nil {
			t.Fatal(err)
		}
		if _, err := worker.Exec(`CREATE TEMP TABLE accountant_copy_command_sentinel (applied BOOLEAN NOT NULL, parent_id UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001' REFERENCES accountant_copy_commit_parent(id) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
			t.Fatal(err)
		}
	}
	service := &commandCopyService{sentinelTable: table, preflightErr: preflightErr}
	if commitFail {
		service.sentinelTable = "accountant_copy_command_sentinel"
	}
	if fail {
		service.fail = errors.New("forced apply failure")
	}
	oldOpen, oldBegin, oldService := openAccountantCopyDB, beginAccountantCopyTx, newAccountantCopyService
	openAccountantCopyDB = func(string, string) (*sql.DB, error) { return worker, nil }
	beginAccountantCopyTx = func(ctx context.Context, db *sql.DB, opts *sql.TxOptions) (*sql.Tx, error) {
		service.beginCalls++
		if opts == nil || opts.Isolation != sql.LevelSerializable {
			t.Fatalf("transaction options = %+v, want serializable", opts)
		}
		return db.BeginTx(ctx, opts)
	}
	newAccountantCopyService = func(*sql.DB) accountantcopy.CopyService { return service }
	t.Cleanup(func() {
		openAccountantCopyDB, beginAccountantCopyTx, newAccountantCopyService = oldOpen, oldBegin, oldService
	})
	cmd := newAccountantPausalCopyCommand()
	_ = cmd.Flags().Set("from", "from@example.test")
	_ = cmd.Flags().Set("to", "to@example.test")
	_ = cmd.Flags().Set("pibs-file", file)
	_ = cmd.Flags().Set("dry-run", map[bool]string{true: "true", false: "false"}[dry])
	var out strings.Builder
	service.output = &out
	cmd.SetOut(&out)
	err = runAccountantPausalCopy(cmd, nil)
	var writes int
	if queryErr := observer.QueryRow(`SELECT count(*) FROM ` + table).Scan(&writes); queryErr != nil {
		t.Fatal(queryErr)
	}
	if dry && writes != 0 {
		t.Fatalf("dry-run committed %d sentinel writes", writes)
	}
	if !dry && !fail && !commitFail && preflightErr == nil && writes != 1 {
		t.Fatalf("successful command committed %d sentinel writes", writes)
	}
	if (fail || commitFail || preflightErr != nil) && writes != 0 {
		t.Fatalf("failed command committed %d sentinel writes", writes)
	}
	return service, out.String(), err
}

func TestAccountantPausalCopyCombinesInputAndPreflightDiagnosticsWithoutApplying(t *testing.T) {
	for _, dry := range []bool{true, false} {
		t.Run(map[bool]string{true: "dry-run", false: "apply"}[dry], func(t *testing.T) {
			businessErr := fmt.Errorf("PIB %s: %w", "100000016", accountantcopy.ErrTargetPIBConflict)
			service, output, err := runCommandWithFakeServiceInput(t, dry, false, false, "not-a-pib\n100000016\n", businessErr)
			if err == nil || !errors.Is(err, accountantcopy.ErrInvalidPIB) || !errors.Is(err, accountantcopy.ErrTargetPIBConflict) {
				t.Fatalf("error = %v, want input and business diagnostics", err)
			}
			if !service.preflight || !reflect.DeepEqual(service.preflightReq.PIBs, []string{"100000016"}) {
				t.Fatalf("preflight request = %#v, want retained valid candidate", service.preflightReq)
			}
			if service.beginCalls != 0 || service.applied || output != "" {
				t.Fatalf("begin=%d applied=%v output=%q, want no write path or approved output", service.beginCalls, service.applied, output)
			}
		})
	}
}

func TestAccountantPausalCopyDryRunDoesNotStartWriteTransaction(t *testing.T) {
	service, _, err := runCommandWithFakeService(t, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !service.preflight {
		t.Fatal("preflight was not called")
	}
	if service.applied {
		t.Fatal("dry-run invoked ApplyTx")
	}
	if service.beginCalls != 0 {
		t.Fatalf("dry-run began %d transactions, want 0", service.beginCalls)
	}
}

func TestAccountantPausalCopyOrdersPlanBeforeApplyAndCommits(t *testing.T) {
	service, output, err := runCommandWithFakeService(t, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !service.applied || service.txIsolation != "serializable" {
		t.Fatalf("ApplyTx transaction = %q", service.txIsolation)
	}
	if service.beginCalls != 1 {
		t.Fatalf("apply began %d transactions, want 1", service.beginCalls)
	}
	if strings.Index(output, "Accountant copy plan") >= strings.Index(output, "Accountant copy report") {
		t.Fatalf("output did not report plan before report: %q", output)
	}
	if !strings.Contains(output, "status: committed") || strings.Contains(output, "status: rolled-back") {
		t.Fatalf("output = %q", output)
	}
}

func TestAccountantPausalCopyRollsBackAndReportsFailure(t *testing.T) {
	service, output, err := runCommandWithFakeService(t, false, true)
	if err == nil || !service.applied {
		t.Fatalf("err=%v applied=%v", err, service.applied)
	}
	if !strings.Contains(output, "status: rolled-back") || strings.Contains(output, "status: committed") {
		t.Fatalf("output = %q", output)
	}
}

type accountantCopyDBTestError struct {
	operation string
}

func (e *accountantCopyDBTestError) Error() string {
	return "test database " + e.operation + " failure"
}

type accountantCopyPingDriver struct {
	err error
}

func (d accountantCopyPingDriver) Open(string) (driver.Conn, error) {
	return accountantCopyPingConn{err: d.err}, nil
}

type accountantCopyPingConn struct {
	err error
}

func (c accountantCopyPingConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c accountantCopyPingConn) Close() error                        { return nil }
func (c accountantCopyPingConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c accountantCopyPingConn) Ping(context.Context) error          { return c.err }

func openAccountantCopyPingDB(t *testing.T, pingErr error) *sql.DB {
	t.Helper()
	name := fmt.Sprintf("accountant_copy_ping_%d", atomic.AddUint64(&accountantCopyTestTableID, 1))
	sql.Register(name, accountantCopyPingDriver{err: pingErr})
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func runAccountantPausalCopyWithInjectedDB(t *testing.T, input string, dry bool, open func(string, string) (*sql.DB, error)) (string, error, *commandCopyService) {
	t.Helper()
	t.Setenv("BUH_DATABASE_URL", "postgres://injected.test/accountant-copy")
	file := t.TempDir() + "/pibs"
	if err := os.WriteFile(file, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	oldOpen, oldBegin, oldService := openAccountantCopyDB, beginAccountantCopyTx, newAccountantCopyService
	service := &commandCopyService{}
	openAccountantCopyDB = open
	beginAccountantCopyTx = func(context.Context, *sql.DB, *sql.TxOptions) (*sql.Tx, error) {
		service.beginCalls++
		return nil, errors.New("unexpected transaction begin")
	}
	newAccountantCopyService = func(*sql.DB) accountantcopy.CopyService {
		service.preflight = true
		return service
	}
	t.Cleanup(func() {
		openAccountantCopyDB, beginAccountantCopyTx, newAccountantCopyService = oldOpen, oldBegin, oldService
	})
	cmd := newAccountantPausalCopyCommand()
	_ = cmd.Flags().Set("from", "from@example.test")
	_ = cmd.Flags().Set("to", "to@example.test")
	_ = cmd.Flags().Set("pibs-file", file)
	_ = cmd.Flags().Set("dry-run", fmt.Sprint(dry))
	var output strings.Builder
	cmd.SetOut(&output)
	err := runAccountantPausalCopy(cmd, nil)
	return output.String(), err, service
}

func requireStoppedIncompleteDiagnostic(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "stopped") || !strings.Contains(strings.ToLower(err.Error()), "incomplete") {
		t.Fatalf("error = %v, want stopped/incomplete diagnostic", err)
	}
}

func TestAccountantPausalCopyOpenFailurePreservesInputDiagnosticsAndDoesNotWrite(t *testing.T) {
	nativeErr := &accountantCopyDBTestError{operation: "open"}
	for _, dry := range []bool{true, false} {
		t.Run(map[bool]string{true: "dry-run", false: "apply"}[dry], func(t *testing.T) {
			var opens int
			output, err, service := runAccountantPausalCopyWithInjectedDB(t, "not-a-pib\n100000016\n", dry, func(string, string) (*sql.DB, error) {
				opens++
				return nil, nativeErr
			})
			if opens != 1 {
				t.Fatalf("open calls = %d, want 1", opens)
			}
			if !errors.Is(err, accountantcopy.ErrInvalidPIB) || !errors.Is(err, nativeErr) {
				t.Fatalf("error = %v, want invalid PIB and exact open cause", err)
			}
			requireStoppedIncompleteDiagnostic(t, err)
			if service.preflight || service.beginCalls != 0 || service.applied || output != "" {
				t.Fatalf("preflight=%v begin=%d applied=%v output=%q, want no plan/report/write path", service.preflight, service.beginCalls, service.applied, output)
			}
		})
	}
}

func TestAccountantPausalCopyPingFailurePreservesInputDiagnosticsAndDoesNotWrite(t *testing.T) {
	nativeErr := &accountantCopyDBTestError{operation: "ping"}
	for _, dry := range []bool{true, false} {
		t.Run(map[bool]string{true: "dry-run", false: "apply"}[dry], func(t *testing.T) {
			var opens int
			output, err, service := runAccountantPausalCopyWithInjectedDB(t, "not-a-pib\n100000016\n", dry, func(string, string) (*sql.DB, error) {
				opens++
				return openAccountantCopyPingDB(t, nativeErr), nil
			})
			if opens != 1 {
				t.Fatalf("open calls = %d, want 1", opens)
			}
			if !errors.Is(err, accountantcopy.ErrInvalidPIB) || !errors.Is(err, nativeErr) {
				t.Fatalf("error = %v, want invalid PIB and exact ping cause", err)
			}
			requireStoppedIncompleteDiagnostic(t, err)
			if service.preflight || service.beginCalls != 0 || service.applied || output != "" {
				t.Fatalf("preflight=%v begin=%d applied=%v output=%q, want no plan/report/write path", service.preflight, service.beginCalls, service.applied, output)
			}
		})
	}
}

func testAccountantCopyPIB(prefix int) string {
	value := fmt.Sprintf("%08d", prefix)
	p := 10
	for _, ch := range value {
		p = (p + int(ch-'0')) % 10
		if p == 0 {
			p = 10
		}
		p = (p * 2) % 11
	}
	return fmt.Sprintf("%s%d", value, (11-p)%10)
}

func TestRecoverableAccountantCopyInputRequiresOnlyRecoverableFindings(t *testing.T) {
	req := accountantcopy.Request{PIBs: []string{"100000016"}}
	invalid := fmt.Errorf("line 1: %w", accountantcopy.ErrInvalidPIB)
	duplicate := fmt.Errorf("line 3: %w", accountantcopy.ErrDuplicatePIB)
	recoverable := []struct {
		name string
		err  error
	}{
		{"wrapped_invalid", invalid},
		{"wrapped_duplicate", duplicate},
		{"nested_join", fmt.Errorf("parse PIB file: %w", errors.Join(invalid, fmt.Errorf("more findings: %w", errors.Join(duplicate, invalid))))},
	}
	for _, tt := range recoverable {
		t.Run(tt.name, func(t *testing.T) {
			if !recoverableAccountantCopyInput(tt.err, req) {
				t.Fatalf("recoverableAccountantCopyInput(%v) = false, want true for only invalid/duplicate findings", tt.err)
			}
		})
	}

	fatal := []struct {
		name string
		err  error
	}{
		{"native_io", io.ErrUnexpectedEOF},
		{"canceled", context.Canceled},
		{"deadline", context.DeadlineExceeded},
		{"line_limit", accountantcopy.ErrLineTooLong},
		{"file_limit", accountantcopy.ErrInputTooLarge},
		{"pib_limit", accountantcopy.ErrTooManyPIBs},
		{"empty_input", accountantcopy.ErrEmptyInput},
		{"unknown", errors.New("unrecognized input failure")},
	}
	for _, tt := range fatal {
		t.Run("nested_"+tt.name, func(t *testing.T) {
			err := fmt.Errorf("parse PIB file: %w", errors.Join(invalid,
				fmt.Errorf("later input: %w", errors.Join(duplicate, fmt.Errorf("read input: %w", tt.err)))))
			if recoverableAccountantCopyInput(err, req) {
				t.Fatalf("recoverableAccountantCopyInput(%v) = true, want false when any nested cause is nonrecoverable", err)
			}
		})
	}
}

func TestAccountantPausalCopyNonrecoverableInputDoesNotOpenDatabase(t *testing.T) {
	var input strings.Builder
	for i := 0; i <= accountantcopy.MaxPIBs; i++ {
		input.WriteString(testAccountantCopyPIB(i))
		input.WriteByte('\n')
	}
	var opens int
	_, err, service := runAccountantPausalCopyWithInjectedDB(t, input.String(), false, func(string, string) (*sql.DB, error) {
		opens++
		return nil, errors.New("database must not open")
	})
	if err == nil || !errors.Is(err, accountantcopy.ErrTooManyPIBs) {
		t.Fatalf("error = %v, want too-many-PIBs", err)
	}
	if opens != 0 || service.preflight || service.beginCalls != 0 {
		t.Fatalf("open=%d preflight=%v begin=%d, want no database or write path", opens, service.preflight, service.beginCalls)
	}
}

func TestAccountantPausalCopyReportsCommitFailure(t *testing.T) {
	service, output, err := runCommandWithFakeServiceOptions(t, false, false, true)
	if err == nil || !service.applied {
		t.Fatalf("err=%v applied=%v, want commit failure", err, service.applied)
	}
	if !strings.Contains(err.Error(), "commit copy") {
		t.Fatalf("err = %v, want commit error", err)
	}
	if !strings.Contains(output, "status: rolled-back") || strings.Contains(output, "status: committed") {
		t.Fatalf("output = %q", output)
	}
}
