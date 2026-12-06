package cmd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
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
	output             *strings.Builder
	sentinelTable      string
}

func (s *commandCopyService) Preflight(context.Context, accountantcopy.Request) (accountantcopy.Plan, error) {
	s.preflight = true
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
	t.Helper()
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for command transaction tests")
	}
	t.Setenv("BUH_DATABASE_URL", url)
	file := t.TempDir() + "/pibs"
	if err := os.WriteFile(file, []byte("100000008\n"), 0600); err != nil {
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
	service := &commandCopyService{sentinelTable: table}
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
	if !dry && !fail && !commitFail && writes != 1 {
		t.Fatalf("successful command committed %d sentinel writes", writes)
	}
	if (fail || commitFail) && writes != 0 {
		t.Fatalf("failed command committed %d sentinel writes", writes)
	}
	return service, out.String(), err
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
