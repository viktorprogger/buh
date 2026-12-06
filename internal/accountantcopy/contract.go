// Package accountantcopy defines the contract for copying accountant-owned
// paušal data. Database and validation behavior are intentionally not
// implemented in this scaffolding package.
package accountantcopy

import (
	"context"
	"database/sql"
	"errors"
)

const (
	MaxPIBs          = 200
	MaxPIBLineBytes  = 128
	MaxPIBFileBytes  = 32 * 1024
	StatusPlanned    = "planned"
	StatusCommitted  = "committed"
	StatusRolledBack = "rolled-back"
)

var (
	ErrNotImplemented = errors.New("accountantcopy: behavior not implemented")
	ErrInvalidPIB     = errors.New("accountantcopy: invalid PIB")
	ErrDuplicatePIB   = errors.New("accountantcopy: duplicate PIB")
	ErrEmptyInput     = errors.New("accountantcopy: empty PIB input")
	ErrTooManyPIBs    = errors.New("accountantcopy: too many PIBs")
	ErrInputTooLarge  = errors.New("accountantcopy: input file too large")
	ErrLineTooLong    = errors.New("accountantcopy: input line too long")

	ErrInvalidRequest          = errors.New("accountantcopy: invalid request")
	ErrAccountantNotFound      = errors.New("accountantcopy: accountant account not found")
	ErrIdenticalAccounts       = errors.New("accountantcopy: source and target accounts are identical")
	ErrSourcePIBNotFound       = errors.New("accountantcopy: source PIB not found in accountant scope")
	ErrTargetPIBConflict       = errors.New("accountantcopy: target PIB conflict")
	ErrUnsupportedSourceState  = errors.New("accountantcopy: unsupported or corrupt source state")
	ErrOwnershipCorruption     = errors.New("accountantcopy: ownership/XOR corruption")
	ErrUnsupportedHistoryActor = errors.New("accountantcopy: unsupported slip-history actor semantics")
	ErrStalePlan               = errors.New("accountantcopy: stale plan")
)

// Request is the complete operator request. PIBs are kept in input order.
type Request struct {
	From   string
	To     string
	PIBs   []string
	DryRun bool
}

// Counts describes the approved graph and explicitly omitted pairing data.
type Counts struct {
	Profiles      int
	Slips         int
	Books         int
	Entries       int
	History       int
	OmittedMerges int
}

// PlanItem is one deterministic source profile in a plan.
type PlanItem struct {
	PIB               string
	SourceName        string
	Counts            Counts
	PairingCleared    bool
	SourceFingerprint string
}

// Plan is the read-only preflight result and printable operation plan.
type Plan struct {
	From           string
	To             string
	Items          []PlanItem
	Counts         Counts
	PairingCleared bool
}

// Report is the outcome of a planned operation.
type Report struct {
	Status         string
	From           string
	To             string
	Items          []PlanItem
	Counts         Counts
	PairingCleared bool
	Committed      bool
	RolledBack     bool
}

// CopyService separates read-only preflight from one-transaction apply.
type CopyService interface {
	Preflight(context.Context, Request) (Plan, error)
	Apply(context.Context, Request, Plan) (Report, error)
	ApplyTx(context.Context, *sql.Tx, Request, Plan) (Report, error)
}

// Service is the future database-backed implementation boundary.
type Service struct {
	db *sql.DB
}

func NewService(db *sql.DB) *Service { return &Service{db: db} }
