package accountantcopy_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"buh/internal/accountantcopy"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestPreflightRejectsEmptyAndInvalidPIBWithoutDatabase(t *testing.T) {
	svc := accountantcopy.NewService(nil)
	for name, req := range map[string]accountantcopy.Request{
		"empty":        {From: "source@example.test", To: "target@example.test"},
		"malformed":    {From: "source@example.test", To: "target@example.test", PIBs: []string{"12345678"}},
		"bad checksum": {From: "source@example.test", To: "target@example.test", PIBs: []string{"100000009"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.Preflight(context.Background(), req)
			want := accountantcopy.ErrEmptyInput
			if name != "empty" {
				want = accountantcopy.ErrInvalidPIB
			}
			if !errors.Is(err, want) {
				t.Fatalf("Preflight error = %v, want errors.Is(..., %v)", err, want)
			}
		})
	}
}

func TestPreflightRejectsIdenticalAccountsWithoutDatabase(t *testing.T) {
	svc := accountantcopy.NewService(nil)
	_, err := svc.Preflight(context.Background(), accountantcopy.Request{
		From: "same@example.test",
		To:   "same@example.test",
		PIBs: []string{"100000008"},
	})
	if !errors.Is(err, accountantcopy.ErrIdenticalAccounts) {
		t.Fatalf("Preflight error = %v, want errors.Is(..., ErrIdenticalAccounts)", err)
	}
}

func TestPreflightHardLimitRejectsBeforeDatabase(t *testing.T) {
	valid := strings.Fields(pibLines(accountantcopy.MaxPIBs + 1))
	mixed := append([]string(nil), valid...)
	mixed[1] = "not-a-pib"
	mixed[2] = mixed[0]
	for _, tt := range []struct {
		name     string
		pibs     []string
		findings []error
	}{
		{name: "valid", pibs: valid},
		{
			name: "raw_count_exceeds_limit_after_filtering", pibs: mixed,
			findings: []error{accountantcopy.ErrInvalidPIB, accountantcopy.ErrDuplicatePIB},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			probe := &preflightDatabaseProbe{err: errors.New("unexpected database access for over-limit request")}
			db := sql.OpenDB(probe)
			t.Cleanup(func() { _ = db.Close() })

			plan, err := accountantcopy.NewService(db).Preflight(context.Background(), accountantcopy.Request{
				From: "source@example.test", To: "target@example.test", PIBs: tt.pibs,
			})
			if err == nil {
				t.Fatal("Preflight accepted a request exceeding the hard PIB limit")
			}
			for _, want := range append(tt.findings, accountantcopy.ErrTooManyPIBs) {
				if !errors.Is(err, want) {
					t.Errorf("error = %v, want preserved errors.Is(..., %v)", err, want)
				}
			}
			if calls := probe.calls.Load(); calls != 0 {
				t.Errorf("database connection attempts = %d, want zero for an over-limit request", calls)
			}
			if errors.Is(err, probe.err) {
				t.Errorf("error = %v, want no misleading database failure after the hard bound", err)
			}
			if message := strings.ToLower(err.Error()); !strings.Contains(message, "stopped") && !strings.Contains(message, "incomplete") {
				t.Errorf("error = %v, want explicit stopped/incomplete diagnostic", err)
			}
			if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
				t.Errorf("plan = %#v, want no approved or partial plan", plan)
			}
		})
	}
}

// A connection attempt is already forbidden database work. No connection is
// provided, so this probe never contacts PostgreSQL or relies on a test URL.
type preflightDatabaseProbe struct {
	calls atomic.Int32
	err   error
}

func (p *preflightDatabaseProbe) Connect(context.Context) (driver.Conn, error) {
	p.calls.Add(1)
	return nil, p.err
}

func (p *preflightDatabaseProbe) Driver() driver.Driver { return p }

func (p *preflightDatabaseProbe) Open(string) (driver.Conn, error) {
	return p.Connect(context.Background())
}

func TestPreflightAggregatesInvalidDirectPIBAndLaterBusinessFinding(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{targetConflict: true})
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"bad", "100000008", "100000016"}}
	plan, err := fixture.service.Preflight(context.Background(), req)
	if !errors.Is(err, accountantcopy.ErrInvalidPIB) || !errors.Is(err, accountantcopy.ErrTargetPIBConflict) {
		t.Fatalf("error = %v, want invalid PIB and target conflict", err)
	}
	if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
		t.Fatalf("plan = %#v, want no approved or partial plan", plan)
	}
	if strings.Index(err.Error(), "bad") > strings.Index(err.Error(), "100000008") {
		t.Fatalf("diagnostics are not in request order: %v", err)
	}
}

func TestPreflightCollectsIndependentFindingsWithinAndAcrossPIBs(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{mergedBook: true, invalidHistoryActor: true, targetConflict: true})
	req := accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008", "100000016", "100000024"}}
	plan, err := fixture.service.Preflight(context.Background(), req)
	for _, want := range []error{accountantcopy.ErrTargetPIBConflict, accountantcopy.ErrUnsupportedSourceState, accountantcopy.ErrUnsupportedHistoryActor, accountantcopy.ErrSourcePIBNotFound} {
		if !errors.Is(err, want) {
			t.Errorf("error = %v, missing errors.Is(..., %v)", err, want)
		}
	}
	if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
		t.Fatalf("plan = %#v, want no approved or partial plan", plan)
	}
}

func TestPreflightSucceedsWithoutMigrationTracking(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{})
	_, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{
		From: "source@example.test",
		To:   "target@example.test",
		PIBs: []string{"100000008"},
	})
	if err != nil {
		t.Fatalf("Preflight returned error for fixture unique indexes: %v", err)
	}
}

func TestPreflightSucceedsInReadOnlyTransaction(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{})
	// PostgreSQL rejects locking clauses in a READ ONLY transaction; this valid
	// fixture request must remain compatible with Preflight's read-only snapshot.
	_, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{
		From: "source@example.test",
		To:   "target@example.test",
		PIBs: []string{"100000008"},
	})
	if err != nil {
		t.Fatalf("Preflight returned error in read-only transaction: %v", err)
	}
}

func TestPreflightBuildsReadOnlyDeterministicPlan(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{pairedSource: true})
	before := fixture.snapshot(t)
	req := accountantcopy.Request{
		From:   "source@example.test",
		To:     "target@example.test",
		PIBs:   []string{"100000016", "100000008"},
		DryRun: true,
	}

	plan, err := fixture.service.Preflight(context.Background(), req)
	if err != nil {
		t.Fatalf("Preflight returned error: %v", err)
	}
	want := accountantcopy.Plan{
		From: req.From,
		To:   req.To,
		Items: []accountantcopy.PlanItem{
			{PIB: "100000016", SourceName: "Second profile", Counts: accountantcopy.Counts{Profiles: 1, Slips: 2, Books: 1, Entries: 3, History: 4, OmittedMerges: 1}, PairingCleared: true},
			{PIB: "100000008", SourceName: "First profile", Counts: accountantcopy.Counts{Profiles: 1, Slips: 2, Books: 1, Entries: 3, History: 4, OmittedMerges: 1}, PairingCleared: true},
		},
		Counts:         accountantcopy.Counts{Profiles: 2, Slips: 4, Books: 2, Entries: 6, History: 8, OmittedMerges: 2},
		PairingCleared: true,
	}
	for i := range want.Items {
		if plan.Items[i].SourceFingerprint == "" {
			t.Fatalf("plan item %d has empty source fingerprint", i)
		}
		want.Items[i].SourceFingerprint = plan.Items[i].SourceFingerprint
	}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan = %#v, want %#v", plan, want)
	}
	repeated, err := fixture.service.Preflight(context.Background(), req)
	if err != nil {
		t.Fatalf("repeated Preflight returned error: %v", err)
	}
	if !reflect.DeepEqual(repeated, plan) {
		t.Fatalf("repeated plan = %#v, want %#v", repeated, plan)
	}
	if after := fixture.snapshot(t); !reflect.DeepEqual(after, before) {
		t.Fatalf("preflight changed fixture rows: before=%v after=%v", before, after)
	}
}

func TestPreflightIgnoresMigrationMarkers(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{migrationMarkers: []string{"000_old", "048_repair_advance_slip_year", "049_future"}})
	_, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008"}})
	if err != nil {
		t.Fatalf("Preflight returned error despite unrelated migration markers: %v", err)
	}
}

func TestPreflightRejectsInvalidHistoryActor(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{invalidHistoryActor: true})
	before := fixture.snapshot(t)
	_, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008"}})
	if !errors.Is(err, accountantcopy.ErrUnsupportedHistoryActor) {
		t.Fatalf("Preflight error = %v, want errors.Is(..., ErrUnsupportedHistoryActor)", err)
	}
	if after := fixture.snapshot(t); !reflect.DeepEqual(after, before) {
		t.Fatalf("invalid history actor refusal changed fixture rows: before=%v after=%v", before, after)
	}
}

func TestPreflightRefusalsLeaveFixtureUnchanged(t *testing.T) {
	tests := []struct {
		name       string
		options    fixtureOptions
		requestPIB string
		want       error
	}{
		{name: "missing source PIB", options: fixtureOptions{omitSource: true}, requestPIB: "100000008", want: accountantcopy.ErrSourcePIBNotFound},
		{name: "target conflict", options: fixtureOptions{targetConflict: true}, requestPIB: "100000008", want: accountantcopy.ErrTargetPIBConflict},
		{name: "managed book merged", options: fixtureOptions{mergedBook: true}, requestPIB: "100000008", want: accountantcopy.ErrUnsupportedSourceState},
		{name: "ownership XOR corruption", options: fixtureOptions{xorCorruption: true}, requestPIB: "100000008", want: accountantcopy.ErrOwnershipCorruption},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newPreflightFixture(t, tt.options)
			before := fixture.snapshot(t)
			_, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{tt.requestPIB}})
			if !errors.Is(err, tt.want) {
				t.Fatalf("Preflight error = %v, want errors.Is(..., %v)", err, tt.want)
			}
			if after := fixture.snapshot(t); !reflect.DeepEqual(after, before) {
				t.Fatalf("refusal changed fixture rows: before=%v after=%v", before, after)
			}
		})
	}
}

func TestPreflightBeginFailurePreservesInputFindingsAndMarksIncomplete(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	plan, err := fixture.service.Preflight(ctx, accountantcopy.Request{
		From: "source@example.test", To: "target@example.test",
		PIBs: []string{"not-a-pib", "100000008", "100000008"},
	})
	if err == nil {
		t.Fatal("Preflight succeeded with canceled context and invalid input")
	}
	for _, want := range []error{accountantcopy.ErrInvalidPIB, accountantcopy.ErrDuplicatePIB, context.Canceled} {
		if !errors.Is(err, want) {
			t.Errorf("error = %v, want retained errors.Is(..., %v)", err, want)
		}
	}
	if message := strings.ToLower(err.Error()); !strings.Contains(message, "stopped") && !strings.Contains(message, "incomplete") {
		t.Errorf("error = %v, want explicit stopped/incomplete diagnostic", err)
	}
	if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
		t.Errorf("plan = %#v, want no approved or partial plan", plan)
	}
}

func TestPreflightFatalSQLStopsBeforeLaterPIBsAndPreservesFindings(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{targetConflict: true, xorCorruption: true, mergedBook: true})
	before := fixture.snapshot(t)
	// Leave the earlier missing-source PIB independently checkable. On the next
	// PIB, fail only after its target conflict, slip ownership and merged-book
	// findings. Renaming keeps every fixture row available for the safety check.
	if _, err := fixture.db.Exec(`ALTER TABLE kpo_entries RENAME TO unavailable_kpo_entries`); err != nil {
		t.Fatal(err)
	}

	plan, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{
		From: "source@example.test", To: "target@example.test",
		PIBs: []string{"not-a-pib", "100000024", "100000008", "100000008", "100000016"},
	})
	if _, restoreErr := fixture.db.Exec(`ALTER TABLE unavailable_kpo_entries RENAME TO kpo_entries`); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if after := fixture.snapshot(t); !reflect.DeepEqual(after, before) {
		t.Errorf("failed preflight changed fixture rows: before=%v after=%v", before, after)
	}
	if err == nil {
		t.Fatal("Preflight succeeded with an unavailable fixture table")
	}
	for _, want := range []error{
		accountantcopy.ErrInvalidPIB, accountantcopy.ErrDuplicatePIB,
		accountantcopy.ErrSourcePIBNotFound, accountantcopy.ErrTargetPIBConflict,
		accountantcopy.ErrOwnershipCorruption, accountantcopy.ErrUnsupportedSourceState,
	} {
		if !errors.Is(err, want) {
			t.Errorf("error = %v, want earlier errors.Is(..., %v) preserved", err, want)
		}
	}
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || pqErr.Code != "42P01" {
		t.Fatalf("error = %v, want native undefined-table *pq.Error", err)
	}
	// Inspect every returned cause, not just the first errors.As match, so a
	// joined secondary 25P02 cannot be hidden behind the original SQL failure.
	if codes := preflightNativeSQLStates(err); !reflect.DeepEqual(codes, []pq.ErrorCode{"42P01"}) {
		t.Errorf("SQLSTATEs = %v, want only the original 42P01 with no later-PIB/aborted-transaction failure; error = %v", codes, err)
	}
	if strings.Contains(err.Error(), "100000016") {
		t.Errorf("error = %v, want no diagnostic for the PIB pending after fatal SQL", err)
	}
	previous := -1
	for _, finding := range []string{
		accountantcopy.ErrInvalidPIB.Error(), accountantcopy.ErrDuplicatePIB.Error(),
		accountantcopy.ErrSourcePIBNotFound.Error(), accountantcopy.ErrTargetPIBConflict.Error(),
		accountantcopy.ErrOwnershipCorruption.Error(), accountantcopy.ErrUnsupportedSourceState.Error(), pqErr.Error(),
	} {
		index := strings.Index(err.Error(), finding)
		if index <= previous {
			t.Errorf("finding %q missing or out of input/check order in error: %v", finding, err)
		}
		previous = index
	}
	if message := strings.ToLower(err.Error()); !strings.Contains(message, "stopped") && !strings.Contains(message, "incomplete") {
		t.Errorf("error = %v, want explicit stopped/incomplete diagnostic", err)
	}
	if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
		t.Errorf("plan = %#v, want no approved or partial plan", plan)
	}
}

func TestPreflightFatalAccountLookupDoesNotQueryAbortedTransaction(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{})
	before := fixture.snapshot(t)
	if _, err := fixture.db.Exec(`ALTER TABLE accountants RENAME TO unavailable_accountants`); err != nil {
		t.Fatal(err)
	}

	plan, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{
		From: "source@example.test", To: "target@example.test",
		PIBs: []string{"not-a-pib", "100000008", "100000008"},
	})
	if _, restoreErr := fixture.db.Exec(`ALTER TABLE unavailable_accountants RENAME TO accountants`); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if after := fixture.snapshot(t); !reflect.DeepEqual(after, before) {
		t.Errorf("failed preflight changed fixture rows: before=%v after=%v", before, after)
	}
	for _, want := range []error{accountantcopy.ErrInvalidPIB, accountantcopy.ErrDuplicatePIB} {
		if !errors.Is(err, want) {
			t.Errorf("error = %v, want earlier errors.Is(..., %v) preserved", err, want)
		}
	}
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || pqErr.Code != "42P01" {
		t.Fatalf("error = %v, want native account lookup *pq.Error", err)
	}
	if codes := preflightNativeSQLStates(err); !reflect.DeepEqual(codes, []pq.ErrorCode{"42P01"}) {
		t.Errorf("SQLSTATEs = %v, want only the original 42P01 without querying the aborted transaction; error = %v", codes, err)
	}
	if message := strings.ToLower(err.Error()); !strings.Contains(message, "stopped") && !strings.Contains(message, "incomplete") {
		t.Errorf("error = %v, want explicit stopped/incomplete diagnostic", err)
	}
	if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
		t.Errorf("plan = %#v, want no approved or partial plan", plan)
	}
}

func TestPreflightReportsBothMissingAccountsWhenLookupsSucceed(t *testing.T) {
	fixture := newPreflightFixture(t, fixtureOptions{})
	before := fixture.snapshot(t)
	plan, err := fixture.service.Preflight(context.Background(), accountantcopy.Request{
		From: "missing-source@example.test", To: "missing-target@example.test", PIBs: []string{"100000008"},
	})
	if !errors.Is(err, accountantcopy.ErrAccountantNotFound) {
		t.Fatalf("error = %v, want missing-account finding", err)
	}
	for _, finding := range []string{"source account", "missing-source@example.test", "target account", "missing-target@example.test"} {
		if !strings.Contains(err.Error(), finding) {
			t.Errorf("error = %v, missing independently reportable account finding %q", err, finding)
		}
	}
	if codes := preflightNativeSQLStates(err); len(codes) != 0 {
		t.Errorf("SQLSTATEs = %v, want successful SQL lookups with business findings only", codes)
	}
	if errors.Is(err, accountantcopy.ErrSourcePIBNotFound) || errors.Is(err, accountantcopy.ErrTargetPIBConflict) {
		t.Errorf("error = %v, want no dependent PIB findings without accountant identities", err)
	}
	if !reflect.DeepEqual(plan, accountantcopy.Plan{}) {
		t.Errorf("plan = %#v, want no approved or partial plan", plan)
	}
	if after := fixture.snapshot(t); !reflect.DeepEqual(after, before) {
		t.Errorf("missing-account refusal changed fixture rows: before=%v after=%v", before, after)
	}
}

func preflightNativeSQLStates(err error) []pq.ErrorCode {
	var codes []pq.ErrorCode
	var visit func(error)
	visit = func(cause error) {
		switch cause := cause.(type) {
		case *pq.Error:
			codes = append(codes, cause.Code)
		case interface{ Unwrap() []error }:
			for _, child := range cause.Unwrap() {
				visit(child)
			}
		case interface{ Unwrap() error }:
			visit(cause.Unwrap())
		}
	}
	visit(err)
	return codes
}

func TestPreflightPreservesUnderlyingBusinessQueryFailure(t *testing.T) {
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for isolated schema compatibility test")
	}
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	schema := "accountantcopy_schema_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(`SET search_path TO public`); err != nil {
			t.Errorf("reset isolated schema search path %s: %v", schema, err)
		}
		if _, err := db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop isolated schema %s: %v", schema, err)
		}
	})
	if _, err := db.Exec(`SET search_path TO ` + schema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE accountants (id UUID PRIMARY KEY, email TEXT NOT NULL UNIQUE)`); err != nil {
		t.Fatal(err)
	}
	fromID, toID := uuid.New(), uuid.New()
	if _, err := db.Exec(`INSERT INTO accountants (id,email) VALUES ($1,'source@example.test'),($2,'target@example.test')`, fromID, toID); err != nil {
		t.Fatal(err)
	}
	_, err = accountantcopy.NewService(db).Preflight(context.Background(), accountantcopy.Request{From: "source@example.test", To: "target@example.test", PIBs: []string{"100000008"}})
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || pqErr.Code != "42P01" {
		t.Fatalf("Preflight error = %v, want underlying undefined-table *pq.Error (SQLSTATE 42P01)", err)
	}
}

type fixtureOptions struct {
	pairedSource        bool
	omitSource          bool
	targetConflict      bool
	mergedBook          bool
	xorCorruption       bool
	migrationMarkers    []string
	invalidHistoryActor bool
}

type preflightFixture struct {
	db      *sql.DB
	service *accountantcopy.Service
}

func newPreflightFixture(t *testing.T, options fixtureOptions) preflightFixture {
	t.Helper()
	url := os.Getenv("BUH_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUH_TEST_DATABASE_URL is required for accountantcopy database tests")
	}
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	// Use ordinary tables in a private schema so catalog checks and data
	// queries resolve the same fixture objects through current_schema().
	schema := "accountantcopy_fixture_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(`DROP SCHEMA ` + schema + ` CASCADE`); err != nil {
			t.Errorf("drop fixture schema %s: %v", schema, err)
		}
	})
	if _, err := db.Exec(`SET search_path TO ` + schema); err != nil {
		t.Fatal(err)
	}
	slipDDL := `CREATE TABLE slip_records (id UUID PRIMARY KEY, managed_entrepreneur_id UUID REFERENCES managed_entrepreneurs(id) ON DELETE CASCADE, entrepreneur_user_id UUID REFERENCES entrepreneur_users(id) ON DELETE CASCADE, payment_code TEXT NOT NULL, amount TEXT NOT NULL, currency TEXT NOT NULL, purpose TEXT NOT NULL, payee_account TEXT NOT NULL, reference TEXT NOT NULL, payee TEXT NOT NULL, payer TEXT NOT NULL, year INT NOT NULL, advance BOOLEAN NOT NULL, generated_at TIMESTAMPTZ NOT NULL, CONSTRAINT slip_records_owner_xor CHECK ((managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR (managed_entrepreneur_id IS NULL AND entrepreneur_user_id IS NOT NULL)))`
	if options.xorCorruption {
		slipDDL = strings.Replace(slipDDL, ", CONSTRAINT slip_records_owner_xor CHECK ((managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR (managed_entrepreneur_id IS NULL AND entrepreneur_user_id IS NOT NULL))", "", 1)
	}
	for _, ddl := range []string{
		`CREATE TABLE accountants (id UUID PRIMARY KEY, email TEXT NOT NULL UNIQUE, password_hash TEXT NOT NULL, language TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL)`,
		`CREATE TABLE entrepreneur_users (id UUID PRIMARY KEY, email TEXT UNIQUE)`,
		`CREATE TABLE managed_entrepreneurs (id UUID PRIMARY KEY, accountant_id UUID NOT NULL REFERENCES accountants(id) ON DELETE CASCADE, name TEXT NOT NULL, pib TEXT NOT NULL, title TEXT NOT NULL, address TEXT NOT NULL, bank_account TEXT NOT NULL, mb TEXT NOT NULL, taxpayer_code TEXT NOT NULL, activity_code TEXT NOT NULL, entrepreneur_user_id UUID REFERENCES entrepreneur_users(id) ON DELETE RESTRICT, paired_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL, UNIQUE (accountant_id, pib))`,
		slipDDL,
		`CREATE TABLE kpo_books (id UUID PRIMARY KEY, managed_entrepreneur_id UUID REFERENCES managed_entrepreneurs(id) ON DELETE CASCADE, entrepreneur_user_id UUID REFERENCES entrepreneur_users(id) ON DELETE CASCADE, year INT NOT NULL, finalized_at TIMESTAMPTZ, merged_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL, CONSTRAINT kpo_books_owner_xor CHECK ((managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR (managed_entrepreneur_id IS NULL AND entrepreneur_user_id IS NOT NULL)))`,
		`CREATE UNIQUE INDEX kpo_books_managed_year_idx ON kpo_books (managed_entrepreneur_id, year) WHERE managed_entrepreneur_id IS NOT NULL`,
		`CREATE UNIQUE INDEX kpo_books_user_year_idx ON kpo_books (entrepreneur_user_id, year) WHERE entrepreneur_user_id IS NOT NULL`,
		`CREATE TABLE kpo_entries (id UUID PRIMARY KEY, kpo_book_id UUID NOT NULL REFERENCES kpo_books(id) ON DELETE CASCADE, position INT NOT NULL, collection_date DATE NOT NULL, invoice_number TEXT NOT NULL, description TEXT NOT NULL, product_revenue NUMERIC NOT NULL, service_revenue NUMERIC NOT NULL, original_product_revenue NUMERIC NOT NULL, original_service_revenue NUMERIC NOT NULL, currency TEXT NOT NULL, rate_unit INT NOT NULL, rate_middle NUMERIC NOT NULL, rate_effective_date DATE NOT NULL, rate_fetched_at TIMESTAMPTZ NOT NULL, rate_source_url TEXT NOT NULL, rate_status TEXT NOT NULL CHECK (rate_status IN ('applied','pending')), created_at TIMESTAMPTZ NOT NULL)`,
		`CREATE TABLE slip_history (id UUID PRIMARY KEY, slip_id UUID NOT NULL REFERENCES slip_records(id) ON DELETE CASCADE, event TEXT NOT NULL, actor_type TEXT NOT NULL, actor_id UUID NOT NULL, changes JSONB NOT NULL, changed_at TIMESTAMPTZ NOT NULL)`,
		`CREATE INDEX slip_history_slip_id_idx ON slip_history (slip_id)`,
		`CREATE TABLE slip_merges (id UUID PRIMARY KEY, managed_entrepreneur_id UUID NOT NULL REFERENCES managed_entrepreneurs(id) ON DELETE CASCADE, year INT NOT NULL, merged_at TIMESTAMPTZ NOT NULL, merged_by UUID NOT NULL, UNIQUE (managed_entrepreneur_id, year))`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("create fixture table: %v", err)
		}
	}
	if len(options.migrationMarkers) > 0 {
		if _, err := db.Exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
			t.Fatal(err)
		}
		for _, marker := range options.migrationMarkers {
			if _, err := db.Exec(`INSERT INTO schema_migrations (name, applied_at) VALUES ($1, '2026-01-01 00:00:00+00')`, marker); err != nil {
				t.Fatal(err)
			}
		}
	}

	sourceAccount := uuid.New()
	targetAccount := uuid.New()
	user := uuid.New()
	if _, err := db.Exec(`INSERT INTO accountants (id,email,password_hash,language,created_at) VALUES ($1,$2,'hash','sr','2026-01-01 00:00:00+00'),($3,$4,'hash','sr','2026-01-01 00:00:00+00')`, sourceAccount, "source@example.test", targetAccount, "target@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO entrepreneur_users (id,email) VALUES ($1,'owner@example.test')`, user); err != nil {
		t.Fatal(err)
	}
	// These rows belong to the entrepreneur user, not to the accountant-owned
	// profile. They must survive a copy and must never appear under the target.
	if _, err := db.Exec(`INSERT INTO slip_records (id,entrepreneur_user_id,payment_code,amount,currency,purpose,payee_account,reference,payee,payer,year,advance,generated_at) VALUES ($1,$2,'user-code','20','RSD','user purpose','user account','user ref','user payee','user payer',2026,false,'2026-01-03 00:00:00+00')`, uuid.New(), user); err != nil {
		t.Fatal(err)
	}
	var userSlip uuid.UUID
	if err := db.QueryRow(`SELECT id FROM slip_records WHERE entrepreneur_user_id=$1`, user).Scan(&userSlip); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO slip_history (id,slip_id,event,actor_type,actor_id,changes,changed_at) VALUES ($1,$2,'user-updated','user',$3,'{"user":true}', '2026-01-03 00:00:00+00')`, uuid.New(), userSlip, user); err != nil {
		t.Fatal(err)
	}
	userBook := uuid.New()
	if _, err := db.Exec(`INSERT INTO kpo_books (id,entrepreneur_user_id,year,created_at) VALUES ($1,$2,2027,'2026-01-03 00:00:00+00')`, userBook, user); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO kpo_entries (id,kpo_book_id,position,collection_date,invoice_number,description,product_revenue,service_revenue,original_product_revenue,original_service_revenue,currency,rate_unit,rate_middle,rate_effective_date,rate_fetched_at,rate_source_url,rate_status,created_at) VALUES ($1,$2,1,'2027-01-01','USER-INV','user entry',20,0,20,0,'RSD',1,1,'2027-01-01','2026-01-03 00:00:00+00','','applied','2026-01-03 00:00:00+00')`, uuid.New(), userBook); err != nil {
		t.Fatal(err)
	}
	profile := uuid.New()
	if !options.omitSource {
		var owner any
		if options.pairedSource {
			owner = user
		}
		paired := "NULL"
		if options.pairedSource {
			paired = "TIMESTAMPTZ '2026-01-02 03:04:05+00'"
		}
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO managed_entrepreneurs (id,accountant_id,name,pib,title,address,bank_account,mb,taxpayer_code,activity_code,entrepreneur_user_id,paired_at,created_at) VALUES ($1,$2,'First profile','100000008','','address','bank','mb','','',$3,%s,'2026-01-01 00:00:00+00')`, paired), profile, sourceAccount, owner); err != nil {
			t.Fatal(err)
		}
		insertGraph(t, db, profile, sourceAccount, options)
	}
	if options.targetConflict {
		if _, err := db.Exec(`INSERT INTO managed_entrepreneurs (id,accountant_id,name,pib,title,address,bank_account,mb,taxpayer_code,activity_code,created_at) VALUES ($1,$2,'Target profile','100000008','','','','','','','2026-01-01 00:00:00+00')`, uuid.New(), targetAccount); err != nil {
			t.Fatal(err)
		}
	}
	// A second profile makes input order observable in the successful plan.
	if !options.omitSource {
		second := uuid.New()
		if _, err := db.Exec(`INSERT INTO managed_entrepreneurs (id,accountant_id,name,pib,title,address,bank_account,mb,taxpayer_code,activity_code,created_at) VALUES ($1,$2,'Second profile','100000016','','','','','','','2026-01-01 00:00:00+00')`, second, sourceAccount); err != nil {
			t.Fatal(err)
		}
		insertGraph(t, db, second, sourceAccount, fixtureOptions{})
	}
	if options.xorCorruption {
		// The invalid owner pair must be present before the check is added. NOT
		// VALID preserves that pre-existing row while exposing the required
		// owner-XOR check to the schema gate.
		if _, err := db.Exec(`ALTER TABLE slip_records ADD CONSTRAINT slip_records_owner_xor CHECK ((managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR (managed_entrepreneur_id IS NULL AND entrepreneur_user_id IS NOT NULL)) NOT VALID`); err != nil {
			t.Fatalf("add slip owner XOR for corruption fixture: %v", err)
		}
	}
	return preflightFixture{db: db, service: accountantcopy.NewService(db)}
}

func fixtureUserID(db *sql.DB, t *testing.T) uuid.UUID {
	t.Helper()
	rows, err := db.Query(`SELECT id FROM entrepreneur_users`)
	if err != nil {
		t.Fatalf("fixture entrepreneur user: %v", err)
	}
	defer rows.Close()
	var id uuid.UUID
	if !rows.Next() {
		t.Fatal("fixture entrepreneur user: no users")
	}
	if err := rows.Scan(&id); err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("fixture entrepreneur user: more than one user")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return id
}

func insertGraph(t *testing.T, db *sql.DB, profile, sourceAccount uuid.UUID, options fixtureOptions) {
	t.Helper()
	book := uuid.New()
	merged := "NULL"
	if options.mergedBook {
		merged = "TIMESTAMPTZ '2026-01-04 00:00:00+00'"
	}
	if _, err := db.Exec(fmt.Sprintf(`INSERT INTO kpo_books (id,managed_entrepreneur_id,year,merged_at,created_at) VALUES ($1,$2,2026,%s,'2026-01-01 00:00:00+00')`, merged), book, profile); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err := db.Exec(`INSERT INTO kpo_entries (id,kpo_book_id,position,collection_date,invoice_number,description,product_revenue,service_revenue,original_product_revenue,original_service_revenue,currency,rate_unit,rate_middle,rate_effective_date,rate_fetched_at,rate_source_url,rate_status,created_at) VALUES ($1,$2,$3,'2026-01-01',$4,'entry',10,0,10,0,'RSD',1,1,'2026-01-01','2026-01-01 00:00:00+00','','applied','2026-01-01 00:00:00+00')`, uuid.New(), book, i, fmt.Sprintf("INV-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		slip := uuid.New()
		var managed, user any = profile, nil
		if options.xorCorruption && i == 0 {
			user = fixtureUserID(db, t)
		}
		code := fmt.Sprintf("code-%d", i)
		if _, err := db.Exec(`INSERT INTO slip_records (id,managed_entrepreneur_id,entrepreneur_user_id,payment_code,amount,currency,purpose,payee_account,reference,payee,payer,year,advance,generated_at) VALUES ($1,$2,$3,$4,'10','RSD','purpose','account',$4,'payee','payer',2026,false,'2026-01-01 00:00:00+00')`, slip, managed, user, code); err != nil {
			t.Fatal(err)
		}
		for h := 0; h < 2; h++ {
			actorType, actorID := "accountant", any(sourceAccount)
			if options.invalidHistoryActor && h == 0 {
				actorID = uuid.New()
			}
			if h == 1 && options.pairedSource {
				actorType, actorID = "entrepreneur", fixtureUserID(db, t)
			}
			if _, err := db.Exec(`INSERT INTO slip_history (id,slip_id,event,actor_type,actor_id,changes,changed_at) VALUES ($1,$2,'updated',$3,$4,'{"amount":123456789.12345678901234567890,"nested":{"ratio":0.000000000000000000123456789}}',$5)`, uuid.New(), slip, actorType, actorID, fmt.Sprintf("2026-01-01 00:00:0%d+00", h)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO slip_merges (id,managed_entrepreneur_id,year,merged_at,merged_by) VALUES ($1,$2,2026,'2026-01-01 00:00:00+00',$3)`, uuid.New(), profile, sourceAccount); err != nil {
		t.Fatal(err)
	}
}

type tableSnapshot struct {
	Count          int
	RowFingerprint string
}

func (f preflightFixture) snapshot(t *testing.T) map[string]tableSnapshot {
	t.Helper()
	snapshot := make(map[string]tableSnapshot)
	for _, table := range []string{"accountants", "entrepreneur_users", "managed_entrepreneurs", "slip_records", "kpo_books", "kpo_entries", "slip_history", "slip_merges"} {
		var state tableSnapshot
		orderColumn := "id"
		query := `SELECT count(*), md5(COALESCE(string_agg(row_to_json(r)::text, '|' ORDER BY r.` + orderColumn + `::text), '')) FROM ` + table + ` AS r`
		if err := f.db.QueryRow(query).Scan(&state.Count, &state.RowFingerprint); err != nil {
			t.Fatalf("snapshot %s: %v", table, err)
		}
		snapshot[table] = state
	}
	return snapshot
}
