package cmd

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/lib/pq"
	"github.com/spf13/cobra"

	"buh/internal/accountantcopy"
	"buh/internal/config"
)

var (
	openAccountantCopyDB = func(driver, dsn string) (*sql.DB, error) {
		return sql.Open(driver, dsn)
	}
	beginAccountantCopyTx = func(ctx context.Context, db *sql.DB, opts *sql.TxOptions) (*sql.Tx, error) {
		return db.BeginTx(ctx, opts)
	}
	newAccountantCopyService = func(db *sql.DB) accountantcopy.CopyService {
		return accountantcopy.NewService(db)
	}
)

var accountantPausalCopyCmd = newAccountantPausalCopyCommand()

func newAccountantPausalCopyCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "accountant-pausal-copy",
		Short: "Copy accountant-owned paušal data by PIB",
		RunE:  runAccountantPausalCopy,
	}
	cmd.Flags().String("from", "", "source accountant email (required)")
	cmd.Flags().String("to", "", "target accountant email (required)")
	cmd.Flags().String("pibs-file", "", "file containing one PIB per line (required)")
	cmd.Flags().Bool("dry-run", false, "perform read-only preflight without applying changes")
	_ = cmd.MarkFlagRequired("from")
	_ = cmd.MarkFlagRequired("to")
	_ = cmd.MarkFlagRequired("pibs-file")
	return cmd
}

func init() {
	rootCmd.AddCommand(accountantPausalCopyCmd)
}

func runAccountantPausalCopy(cmd *cobra.Command, _ []string) error {
	from, err := cmd.Flags().GetString("from")
	if err != nil {
		return fmt.Errorf("read --from: %w", err)
	}
	to, err := cmd.Flags().GetString("to")
	if err != nil {
		return fmt.Errorf("read --to: %w", err)
	}
	pibsFile, err := cmd.Flags().GetString("pibs-file")
	if err != nil {
		return fmt.Errorf("read --pibs-file: %w", err)
	}
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return fmt.Errorf("read --dry-run: %w", err)
	}

	req, err := accountantcopy.LoadRequest(from, to, pibsFile, dryRun)
	if err != nil {
		return fmt.Errorf("load copy request: %w", err)
	}

	cfg := config.Load()
	db, err := openAccountantCopyDB("postgres", cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer db.Close()
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping db: %w", err)
	}

	service := newAccountantCopyService(db)
	plan, err := service.Preflight(ctx, req)
	if err != nil {
		return fmt.Errorf("preflight copy: %w", err)
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), accountantcopy.FormatPlan(plan)); err != nil {
		return fmt.Errorf("write copy plan: %w", err)
	}
	if dryRun {
		return nil
	}

	tx, err := beginAccountantCopyTx(ctx, db, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		report := rolledBackCopyReport(plan)
		_ = writeAccountantCopyReport(cmd, report)
		return fmt.Errorf("begin copy transaction: %w", err)
	}

	report, applyErr := service.ApplyTx(ctx, tx, req, plan)
	if applyErr != nil {
		rollbackErr := tx.Rollback()
		report = rollbackAccountantCopyReport(report, plan)
		if err := writeAccountantCopyReport(cmd, report); err != nil {
			return fmt.Errorf("apply copy: %w (write rollback report: %v)", applyErr, err)
		}
		if rollbackErr != nil {
			return fmt.Errorf("apply copy: %w (rollback: %v)", applyErr, rollbackErr)
		}
		return fmt.Errorf("apply copy: %w", applyErr)
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		report = rollbackAccountantCopyReport(report, plan)
		if reportErr := writeAccountantCopyReport(cmd, report); reportErr != nil {
			return fmt.Errorf("commit copy: %w (write rollback report: %v)", err, reportErr)
		}
		return fmt.Errorf("commit copy: %w", err)
	}

	report.Status = accountantcopy.StatusCommitted
	report.Committed = true
	report.RolledBack = false
	if err := writeAccountantCopyReport(cmd, report); err != nil {
		return fmt.Errorf("write copy report: %w", err)
	}
	return nil
}

func rolledBackCopyReport(plan accountantcopy.Plan) accountantcopy.Report {
	return rollbackAccountantCopyReport(accountantcopy.Report{}, plan)
}

func rollbackAccountantCopyReport(report accountantcopy.Report, plan accountantcopy.Plan) accountantcopy.Report {
	if report.From == "" {
		report.From = plan.From
	}
	if report.To == "" {
		report.To = plan.To
	}
	if len(report.Items) == 0 {
		report.Items = plan.Items
	}
	if !report.PairingCleared {
		report.PairingCleared = plan.PairingCleared
	}
	report.Status = accountantcopy.StatusRolledBack
	report.Committed = false
	report.RolledBack = true
	return report
}

func writeAccountantCopyReport(cmd *cobra.Command, report accountantcopy.Report) error {
	_, err := fmt.Fprint(cmd.OutOrStdout(), accountantcopy.FormatReport(report))
	return err
}
