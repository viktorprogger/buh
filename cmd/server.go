package cmd

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"github.com/spf13/cobra"

	"buh/internal/accessrequest"
	"buh/internal/accountant"
	"buh/internal/auth"
	"buh/internal/config"
	"buh/internal/entrepreneur"
	"buh/internal/entrepreneuruser"
	"buh/internal/importer"
	"buh/internal/sliphistory"
	"buh/internal/sliprecord"
	"buh/internal/uploadqueue"
	"buh/internal/visitlog"
	"buh/internal/web"
)

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Start the web UI server for processing paušal payment slips",
	RunE:  runServer,
}

func init() {
	serverCmd.Flags().StringP("port", "p", "", "Port to listen on (overrides BUH_ADDR)")
	rootCmd.AddCommand(serverCmd)
}

func runServer(cmd *cobra.Command, args []string) error {
	cfg := config.Load()
	if err := cfg.ValidateVisitLogging(); err != nil {
		return fmt.Errorf("visit logging config: %w", err)
	}

	// Allow --port flag to override BUH_ADDR for convenience.
	if p, _ := cmd.Flags().GetString("port"); p != "" {
		cfg.Addr = ":" + p
	}

	// Open database connection.
	db, err := sql.Open("postgres", cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer db.Close()
	if err := db.PingContext(context.Background()); err != nil {
		return fmt.Errorf("ping db: %w", err)
	}

	// Run migrations.
	if err := runMigrations(db); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}

	// Set up accountant repository.
	accountantRepo := accountant.NewRepo(db)

	// Seed default accountant if the table is empty.
	if err := seedDefaultAccountant(accountantRepo); err != nil {
		return fmt.Errorf("seed: %w", err)
	}

	// Load session keys: env vars take priority, then DB-persisted, then generate+persist.
	var hashKey, blockKey []byte
	if cfg.SessionHashKey != "" && cfg.SessionBlockKey != "" {
		b, err := base64.StdEncoding.DecodeString(cfg.SessionHashKey)
		if err != nil {
			return fmt.Errorf("decode BUH_SESSION_HASH_KEY: %w", err)
		}
		hashKey = b
		b, err = base64.StdEncoding.DecodeString(cfg.SessionBlockKey)
		if err != nil {
			return fmt.Errorf("decode BUH_SESSION_BLOCK_KEY: %w", err)
		}
		blockKey = b
	} else {
		var err error
		hashKey, blockKey, err = loadOrGenerateSessionKeys(db)
		if err != nil {
			return fmt.Errorf("session keys: %w", err)
		}
	}

	sessions := auth.NewSessionManager(hashKey, blockKey)
	entrepreneurUserRepo := entrepreneuruser.NewRepo(db)
	accessStore := accessrequest.NewStore(cfg.AccessRequestsFile)
	accessService := accessrequest.NewService(accessStore, accessrequest.Telegram{Token: cfg.TelegramBotToken, ChatID: cfg.TelegramChatID, ThreadID: cfg.TelegramThreadID})
	accessCtx, accessCancel := context.WithCancel(context.Background())
	defer accessCancel()
	accessService.Start(accessCtx)
	handler := web.NewHandler(accountantRepo, entrepreneurUserRepo, sessions, db, accessService)
	if cfg.VisitLoggingEnabled {
		resolver := visitlog.RepositoryResolver{Accountants: accountantRepo, Entrepreneurs: entrepreneurUserRepo}
		handler = visitlog.Middleware(sessions, resolver, log.Default())(handler)
	}

	// Reset any stale 'processing' queue rows left by a previous crash.
	queueRepo := uploadqueue.NewRepo(db)
	if err := queueRepo.ResetStale(context.Background()); err != nil {
		return fmt.Errorf("reset stale queue: %w", err)
	}

	// Start upload workers.
	imp := importer.New(
		entrepreneur.NewRepo(db),
		sliprecord.NewRepo(db),
		sliphistory.NewRepo(db),
	)
	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()
	numWorkers := runtime.NumCPU()
	if numWorkers > 8 {
		numWorkers = 8
	}
	for i := 0; i < numWorkers; i++ {
		w := uploadqueue.NewWorker(queueRepo, imp)
		go w.Run(workerCtx)
	}

	// Graceful shutdown: wait for SIGTERM/SIGINT, then drain in-flight requests.
	srv := &http.Server{Addr: cfg.Addr, Handler: handler}
	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-shutdownCtx.Done()
		workerCancel()
		accessCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()

	log.Printf("Server running at http://localhost%s", cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// runMigrations applies all SQL migration files embedded in db/migrations/.
func runMigrations(db *sql.DB) error {
	migrations := []struct {
		name string
		sql  string
	}{
		{
			name: "001_create_accountants",
			sql: `CREATE EXTENSION IF NOT EXISTS "pgcrypto";
CREATE TABLE IF NOT EXISTS accountants (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    email         TEXT        NOT NULL UNIQUE,
    password_hash TEXT        NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);`,
		},
		{
			name: "002_create_entrepreneurs",
			sql: `CREATE TABLE IF NOT EXISTS entrepreneurs (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    accountant_id UUID        NOT NULL REFERENCES accountants(id) ON DELETE CASCADE,
    name          TEXT        NOT NULL,
    jipd          TEXT        NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (accountant_id, jipd)
);`,
		},
		{
			name: "003_create_slip_records",
			sql: `CREATE TABLE IF NOT EXISTS slip_records (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    entrepreneur_id UUID        NOT NULL REFERENCES entrepreneurs(id) ON DELETE CASCADE,
    payment_code    TEXT        NOT NULL DEFAULT '',
    amount          TEXT        NOT NULL DEFAULT '',
    currency        TEXT        NOT NULL DEFAULT '',
    purpose         TEXT        NOT NULL DEFAULT '',
    payee_account   TEXT        NOT NULL DEFAULT '',
    reference       TEXT        NOT NULL DEFAULT '',
    payee           TEXT        NOT NULL DEFAULT '',
    generated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);`,
		},
		{
			name: "004_add_payer_to_slip_records",
			sql:  `ALTER TABLE slip_records ADD COLUMN IF NOT EXISTS payer TEXT NOT NULL DEFAULT '';`,
		},
		{
			name: "005_rename_jipd_to_pib",
			sql:  `ALTER TABLE entrepreneurs RENAME COLUMN jipd TO pib;`,
		},
		{
			name: "006_create_kpo_books",
			sql: `CREATE TABLE IF NOT EXISTS kpo_books (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    entrepreneur_id UUID        NOT NULL REFERENCES entrepreneurs(id) ON DELETE CASCADE,
    year            INTEGER     NOT NULL,
    finalized_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE(entrepreneur_id, year)
);`,
		},
		{
			name: "007_create_kpo_entries",
			sql: `CREATE TABLE IF NOT EXISTS kpo_entries (
    id              UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    kpo_book_id     UUID          NOT NULL REFERENCES kpo_books(id) ON DELETE CASCADE,
    collection_date DATE          NOT NULL,
    invoice_number  TEXT          NOT NULL DEFAULT '',
    product_revenue NUMERIC(15,2) NOT NULL DEFAULT 0,
    service_revenue NUMERIC(15,2) NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ   NOT NULL DEFAULT now()
);`,
		},
		{
			name: "008_add_title_to_entrepreneurs",
			sql:  `ALTER TABLE entrepreneurs ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT '';`,
		},
		{
			name: "009_add_position_to_kpo_entries",
			sql: `ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS position INTEGER;
UPDATE kpo_entries e
SET position = sub.rn
FROM (
  SELECT id,
         ROW_NUMBER() OVER (PARTITION BY kpo_book_id ORDER BY collection_date, created_at) AS rn
  FROM kpo_entries
) sub
WHERE e.id = sub.id AND e.position IS NULL;
ALTER TABLE kpo_entries ALTER COLUMN position SET NOT NULL;`,
		},
		{
			name: "010_add_year_advance_to_slip_records",
			sql: `ALTER TABLE slip_records ADD COLUMN IF NOT EXISTS year INT NOT NULL DEFAULT 0;
ALTER TABLE slip_records ADD COLUMN IF NOT EXISTS advance BOOLEAN NOT NULL DEFAULT FALSE;`,
		},
		{
			name: "011_add_address_bank_to_entrepreneurs",
			sql: `ALTER TABLE entrepreneurs ADD COLUMN IF NOT EXISTS address TEXT NOT NULL DEFAULT '';
ALTER TABLE entrepreneurs ADD COLUMN IF NOT EXISTS bank_account TEXT NOT NULL DEFAULT '';`,
		},
		{
			name: "012_create_clients",
			sql: `CREATE TABLE IF NOT EXISTS clients (
    id                  UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    entrepreneur_id     UUID        NOT NULL REFERENCES entrepreneurs(id) ON DELETE CASCADE,
    name                TEXT        NOT NULL,
    pib                 TEXT        NOT NULL DEFAULT '',
    registration_number TEXT        NOT NULL DEFAULT '',
    email               TEXT        NOT NULL DEFAULT '',
    address             TEXT        NOT NULL DEFAULT '',
    is_foreign          BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS clients_entrepreneur_id_idx ON clients(entrepreneur_id);`,
		},
		{
			name: "013_create_invoices",
			sql: `CREATE TABLE IF NOT EXISTS invoices (
    id              UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    entrepreneur_id UUID          NOT NULL REFERENCES entrepreneurs(id) ON DELETE CASCADE,
    client_id       UUID          REFERENCES clients(id) ON DELETE SET NULL,
    client_name     TEXT          NOT NULL DEFAULT '',
    invoice_type    TEXT          NOT NULL DEFAULT 'standard',
    invoice_number  TEXT          NOT NULL DEFAULT '',
    issue_date      DATE          NOT NULL,
    period_start    DATE,
    period_end      DATE,
    due_date        DATE,
    currency        TEXT          NOT NULL DEFAULT 'RSD',
    notes           TEXT          NOT NULL DEFAULT '',
    total_rsd       NUMERIC(15,2) NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ   NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS invoice_items (
    id           UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id   UUID          NOT NULL REFERENCES invoices(id) ON DELETE CASCADE,
    description  TEXT          NOT NULL DEFAULT '',
    quantity     NUMERIC(10,2) NOT NULL DEFAULT 1,
    unit_price   NUMERIC(15,2) NOT NULL DEFAULT 0,
    discount_pct NUMERIC(5,2)  NOT NULL DEFAULT 0,
    is_product   BOOLEAN       NOT NULL DEFAULT FALSE,
    position     INTEGER       NOT NULL DEFAULT 0
);`,
		},
		{
			name: "014_create_bank_accounts",
			sql: `CREATE TABLE IF NOT EXISTS bank_accounts (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    entrepreneur_id UUID        NOT NULL REFERENCES entrepreneurs(id) ON DELETE CASCADE,
    account_type    TEXT        NOT NULL DEFAULT 'local',
    bank_name       TEXT        NOT NULL DEFAULT '',
    account_number  TEXT        NOT NULL DEFAULT '',
    iban            TEXT        NOT NULL DEFAULT '',
    swift           TEXT        NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS bank_accounts_entrepreneur_id_idx ON bank_accounts(entrepreneur_id);
CREATE TABLE IF NOT EXISTS correspondent_banks (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    bank_account_id UUID        NOT NULL REFERENCES bank_accounts(id) ON DELETE CASCADE,
    bank_name       TEXT        NOT NULL DEFAULT '',
    swift           TEXT        NOT NULL DEFAULT '',
    bank_address    TEXT        NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);`,
		},
		{
			name: "015_add_bank_account_to_invoices",
			sql: `ALTER TABLE invoices ADD COLUMN IF NOT EXISTS bank_account_id UUID REFERENCES bank_accounts(id) ON DELETE SET NULL;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS correspondent_bank_id UUID REFERENCES correspondent_banks(id) ON DELETE SET NULL;`,
		},
		{
			name: "016_create_entrepreneur_users",
			sql: `CREATE TABLE IF NOT EXISTS entrepreneur_users (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    email         TEXT        UNIQUE,
    password_hash TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);`,
		},
		{
			name: "017_add_entrepreneur_user_id_to_managed",
			sql: `ALTER TABLE entrepreneurs
    ADD COLUMN IF NOT EXISTS entrepreneur_user_id UUID
    REFERENCES entrepreneur_users(id) ON DELETE RESTRICT;`,
		},
		{
			name: "018_repoint_clients_to_entrepreneur_users",
			sql: `DELETE FROM clients;
ALTER TABLE clients DROP CONSTRAINT IF EXISTS clients_entrepreneur_id_fkey;
ALTER TABLE clients DROP COLUMN IF EXISTS entrepreneur_id;
ALTER TABLE clients ADD COLUMN IF NOT EXISTS entrepreneur_user_id UUID NOT NULL
    REFERENCES entrepreneur_users(id) ON DELETE CASCADE;`,
		},
		{
			name: "019_repoint_bank_accounts_to_entrepreneur_users",
			sql: `DELETE FROM bank_accounts;
ALTER TABLE bank_accounts DROP CONSTRAINT IF EXISTS bank_accounts_entrepreneur_id_fkey;
ALTER TABLE bank_accounts DROP COLUMN IF EXISTS entrepreneur_id;
ALTER TABLE bank_accounts ADD COLUMN IF NOT EXISTS entrepreneur_user_id UUID NOT NULL
    REFERENCES entrepreneur_users(id) ON DELETE CASCADE;`,
		},
		{
			name: "020_repoint_invoices_to_entrepreneur_users",
			sql: `DELETE FROM invoices;
ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_entrepreneur_id_fkey;
ALTER TABLE invoices DROP COLUMN IF EXISTS entrepreneur_id;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS entrepreneur_user_id UUID NOT NULL
    REFERENCES entrepreneur_users(id) ON DELETE CASCADE;`,
		},
		{
			name: "021_rebuild_indexes_for_entrepreneur_users",
			sql: `DROP INDEX IF EXISTS clients_entrepreneur_id_idx;
DROP INDEX IF EXISTS bank_accounts_entrepreneur_id_idx;
CREATE INDEX IF NOT EXISTS clients_entrepreneur_user_id_idx ON clients(entrepreneur_user_id);
CREATE INDEX IF NOT EXISTS bank_accounts_entrepreneur_user_id_idx ON bank_accounts(entrepreneur_user_id);
CREATE INDEX IF NOT EXISTS invoices_entrepreneur_user_id_idx ON invoices(entrepreneur_user_id);`,
		},
		{
			name: "022_rename_entrepreneurs_to_managed_entrepreneurs",
			sql:  `ALTER TABLE entrepreneurs RENAME TO managed_entrepreneurs;`,
		},
		{
			name: "023_add_paired_at_to_managed_entrepreneurs",
			sql:  `ALTER TABLE managed_entrepreneurs ADD COLUMN IF NOT EXISTS paired_at TIMESTAMPTZ;`,
		},
		{
			name: "024_create_invitations",
			sql: `CREATE TABLE IF NOT EXISTS invitations (
    id                      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    token                   TEXT        NOT NULL UNIQUE DEFAULT encode(gen_random_bytes(32), 'hex'),
    inviter_type            TEXT        NOT NULL CHECK (inviter_type IN ('accountant','entrepreneur')),
    inviter_id              UUID        NOT NULL,
    invitee_email           TEXT,
    managed_entrepreneur_id UUID        REFERENCES managed_entrepreneurs(id) ON DELETE CASCADE,
    accepted_at             TIMESTAMPTZ,
    expires_at              TIMESTAMPTZ NOT NULL DEFAULT now() + INTERVAL '7 days',
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS invitations_token_idx ON invitations(token);`,
		},
		{
			name: "025_split_kpo_books_owner",
			sql: `ALTER TABLE kpo_books
    ADD COLUMN IF NOT EXISTS managed_entrepreneur_id UUID REFERENCES managed_entrepreneurs(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS entrepreneur_user_id    UUID REFERENCES entrepreneur_users(id)    ON DELETE CASCADE;

UPDATE kpo_books SET managed_entrepreneur_id = entrepreneur_id WHERE managed_entrepreneur_id IS NULL;

ALTER TABLE kpo_books ADD CONSTRAINT kpo_books_owner_xor CHECK (
    (managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR
    (managed_entrepreneur_id IS NULL     AND entrepreneur_user_id IS NOT NULL)
);

ALTER TABLE kpo_books DROP CONSTRAINT IF EXISTS kpo_books_entrepreneur_id_year_key;
ALTER TABLE kpo_books DROP COLUMN IF EXISTS entrepreneur_id;

CREATE UNIQUE INDEX IF NOT EXISTS kpo_books_managed_year ON kpo_books(managed_entrepreneur_id, year)
    WHERE managed_entrepreneur_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS kpo_books_user_year ON kpo_books(entrepreneur_user_id, year)
    WHERE entrepreneur_user_id IS NOT NULL;`,
		},
		{
			name: "026_add_merged_at_to_kpo_books",
			sql:  `ALTER TABLE kpo_books ADD COLUMN IF NOT EXISTS merged_at TIMESTAMPTZ;`,
		},
		{
			name: "027_add_language_to_invoices",
			sql:  `ALTER TABLE invoices ADD COLUMN IF NOT EXISTS language TEXT NOT NULL DEFAULT 'sr';`,
		},
		{
			name: "028_add_mb_and_invoice_flags",
			sql: `ALTER TABLE managed_entrepreneurs ADD COLUMN IF NOT EXISTS mb TEXT NOT NULL DEFAULT '';
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS no_vat BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS no_sign BOOLEAN NOT NULL DEFAULT TRUE;`,
		},
		{
			name: "029_create_slip_history",
			sql: `CREATE TABLE IF NOT EXISTS slip_history (
    id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    slip_id    UUID        NOT NULL,
    event      TEXT        NOT NULL,
    actor_type TEXT        NOT NULL,
    actor_id   UUID        NOT NULL,
    changes    JSONB       NOT NULL DEFAULT '{}',
    changed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS slip_history_slip_id_idx ON slip_history(slip_id);`,
		},
		{
			name: "030_add_taxpayer_activity_code_to_entrepreneurs",
			sql: `ALTER TABLE managed_entrepreneurs ADD COLUMN IF NOT EXISTS taxpayer_code TEXT NOT NULL DEFAULT '';
ALTER TABLE managed_entrepreneurs ADD COLUMN IF NOT EXISTS activity_code TEXT NOT NULL DEFAULT '';`,
		},
		{
			name: "031_add_description_to_kpo_entries",
			sql:  `ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';`,
		},
		{
			name: "032_add_language_to_users",
			sql: `ALTER TABLE accountants ADD COLUMN IF NOT EXISTS language TEXT NOT NULL DEFAULT 'sr';
ALTER TABLE entrepreneur_users ADD COLUMN IF NOT EXISTS language TEXT NOT NULL DEFAULT 'sr';`,
		},
		{
			name: "033_create_app_settings",
			sql: `CREATE TABLE IF NOT EXISTS app_settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);`,
		},
		{
			name: "034_create_upload_queue",
			sql: `CREATE TABLE IF NOT EXISTS upload_batches (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    accountant_id UUID        NOT NULL REFERENCES accountants(id) ON DELETE CASCADE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS upload_queue (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id      UUID        NOT NULL REFERENCES upload_batches(id) ON DELETE CASCADE,
    accountant_id UUID        NOT NULL REFERENCES accountants(id) ON DELETE CASCADE,
    filename      TEXT        NOT NULL,
    file_data     BYTEA,
    status        TEXT        NOT NULL DEFAULT 'pending',
    error_text    TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    claimed_at    TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS upload_queue_pending_idx ON upload_queue(created_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS upload_queue_batch_idx   ON upload_queue(batch_id);
CREATE TABLE IF NOT EXISTS upload_results (
    id                  UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id            UUID        NOT NULL REFERENCES upload_batches(id) ON DELETE CASCADE,
    filename            TEXT        NOT NULL,
    entrepreneur_name   TEXT        NOT NULL DEFAULT '',
    entrepreneur_id     UUID,
    is_new_entrepreneur BOOLEAN     NOT NULL DEFAULT FALSE,
    slips_created       INT         NOT NULL DEFAULT 0,
    slips_updated       INT         NOT NULL DEFAULT 0,
    processed_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS upload_results_batch_idx ON upload_results(batch_id);`,
		},
		{
			name: "035_slip_records_xor_owner",
			sql: `ALTER TABLE slip_records RENAME COLUMN entrepreneur_id TO managed_entrepreneur_id;
ALTER TABLE slip_records ALTER COLUMN managed_entrepreneur_id DROP NOT NULL;
ALTER TABLE slip_records ADD COLUMN entrepreneur_user_id UUID REFERENCES entrepreneur_users(id) ON DELETE CASCADE;
ALTER TABLE slip_records ADD CONSTRAINT slip_records_owner_xor CHECK (
    (managed_entrepreneur_id IS NOT NULL AND entrepreneur_user_id IS NULL) OR
    (managed_entrepreneur_id IS NULL AND entrepreneur_user_id IS NOT NULL)
);`,
		},
		{
			name: "036_create_slip_merges",
			sql: `CREATE TABLE IF NOT EXISTS slip_merges (
    id                      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    managed_entrepreneur_id UUID        NOT NULL REFERENCES managed_entrepreneurs(id) ON DELETE CASCADE,
    year                    INT         NOT NULL,
    merged_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    merged_by               UUID        NOT NULL,
    UNIQUE (managed_entrepreneur_id, year)
);`,
		},
		{
			name: "037_add_pending_notice_to_users",
			sql: `ALTER TABLE accountants ADD COLUMN IF NOT EXISTS pending_notice TEXT NOT NULL DEFAULT '';
ALTER TABLE entrepreneur_users ADD COLUMN IF NOT EXISTS pending_notice TEXT NOT NULL DEFAULT '';`,
		},
		{
			name: "038_drop_not_null_managed_entrepreneur_id",
			sql:  `ALTER TABLE slip_records ALTER COLUMN managed_entrepreneur_id DROP NOT NULL;`,
		},
		{
			name: "039_slip_records_user_purpose_unique",
			sql: `DELETE FROM slip_records
WHERE id IN (
    SELECT id FROM (
        SELECT id, ROW_NUMBER() OVER (
            PARTITION BY entrepreneur_user_id, purpose, year, advance
            ORDER BY generated_at DESC
        ) AS rn
        FROM slip_records
        WHERE entrepreneur_user_id IS NOT NULL
    ) t
    WHERE rn > 1
);
CREATE UNIQUE INDEX slip_records_user_purpose_uniq
    ON slip_records (entrepreneur_user_id, purpose, year, advance)
    WHERE entrepreneur_user_id IS NOT NULL;`,
		},
		{
			name: "040_create_exchange_rates",
			sql: `CREATE TABLE IF NOT EXISTS exchange_rates (
    requested_date DATE NOT NULL,
    currency TEXT NOT NULL,
    effective_date DATE NOT NULL,
    unit INTEGER NOT NULL,
    middle_rate NUMERIC(15,6) NOT NULL,
    fetched_at TIMESTAMPTZ NOT NULL,
    source_url TEXT NOT NULL,
    PRIMARY KEY (requested_date, currency)
);
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS original_product_revenue NUMERIC(15,2) NOT NULL DEFAULT 0;
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS original_service_revenue NUMERIC(15,2) NOT NULL DEFAULT 0;
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS currency TEXT NOT NULL DEFAULT 'RSD';
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS rate_unit INTEGER NOT NULL DEFAULT 1;
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS rate_middle NUMERIC(15,6) NOT NULL DEFAULT 1;
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS rate_effective_date DATE NOT NULL DEFAULT CURRENT_DATE;
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS rate_fetched_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS rate_source_url TEXT NOT NULL DEFAULT '';
UPDATE kpo_entries
SET original_product_revenue = product_revenue,
    original_service_revenue = service_revenue,
    currency = 'RSD', rate_unit = 1, rate_middle = 1,
    rate_effective_date = collection_date, rate_source_url = ''
WHERE currency = 'RSD';`,
		},
		{
			name: "041_add_pending_rate_status",
			sql: `ALTER TABLE kpo_entries ADD COLUMN IF NOT EXISTS rate_status TEXT NOT NULL DEFAULT 'applied';
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS original_total NUMERIC(15,2) NOT NULL DEFAULT 0;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS rate_status TEXT NOT NULL DEFAULT 'applied';
UPDATE kpo_entries SET rate_status = 'applied' WHERE rate_status IS NULL OR rate_status = '';
-- Before this migration invoices did not retain their source amount. Preserve
-- their existing persisted RSD total instead of leaving the new field at zero.
UPDATE invoices SET original_total = total_rsd WHERE original_total = 0;
UPDATE invoices SET rate_status = 'applied' WHERE rate_status IS NULL OR rate_status = '';
ALTER TABLE kpo_entries ADD CONSTRAINT kpo_entries_rate_status CHECK (rate_status IN ('applied','pending'));
ALTER TABLE invoices ADD CONSTRAINT invoices_rate_status CHECK (rate_status IN ('applied','pending'));
`,
		},
		{
			name: "042_create_app_updates",
			sql: `CREATE TABLE IF NOT EXISTS app_updates (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title_sr     TEXT NOT NULL,
    body_sr      TEXT NOT NULL,
    title_en     TEXT NOT NULL,
    body_en      TEXT NOT NULL,
    title_ru     TEXT NOT NULL,
    body_ru      TEXT NOT NULL,
    published_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS app_updates_published_at_idx
    ON app_updates (published_at DESC);

CREATE TABLE IF NOT EXISTS app_update_reads (
    update_id UUID NOT NULL REFERENCES app_updates(id) ON DELETE CASCADE,
    user_type TEXT NOT NULL CHECK (user_type IN ('accountant', 'entrepreneur')),
    user_id   UUID NOT NULL,
    read_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (update_id, user_type, user_id)
);
CREATE INDEX IF NOT EXISTS app_update_reads_user_idx
    ON app_update_reads (user_type, user_id);

-- Manual initial entries. Future entries should be added in a follow-up
-- migration with explicit publication timestamps and all three translations.
INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES
(
    '00000000-0000-0000-0000-000000000042',
    'Избор валуте у КПО',
    'У КПО књизи сада можете да изаберете валуту прихода. Износ у RSD се израчунава по историјском средњем курсу НБС-а за датум ставке.',
    'Currency selection in the KPO book',
    'You can now choose the income currency directly in the KPO book. The RSD amount is calculated using the NBS historical middle rate for the entry date.',
    'Выбор валюты в КПО',
    'Теперь в книге КПО можно выбрать валюту дохода. Сумма в RSD рассчитывается по историческому среднему курсу НБС на дату записи.',
    '2026-08-17T00:00:00Z'
),
(
    '00000000-0000-0000-0000-000000000043',
    'Преузимање више уплатница одједном',
    'На листи уплатница сада можете означити више ставки и преузети их заједно у једном ZIP архиву.',
    'Download multiple payment slips at once',
    'On the payment slips list, you can now select several slips and download them together in a single ZIP archive.',
    'Скачивание нескольких платёжных поручений',
    'В списке платёжных поручений теперь можно выбрать несколько записей и скачать их одним ZIP-архивом.',
    '2026-08-18T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
`,
		},
		{
			name: "043_update_initial_app_updates_content",
			sql: `-- Render the initial production updates as semantic HTML and publish them on
-- the intended date. Keep this migration limited to the two production rows.
UPDATE app_updates
SET body_sr = CASE id
        WHEN '00000000-0000-0000-0000-000000000042' THEN '<p>У КПО књизи сада можете да изаберете валуту прихода. Износ у RSD се израчунава по историјском средњем курсу НБС-а за датум ставке.</p>'
        WHEN '00000000-0000-0000-0000-000000000043' THEN '<p>На листи уплатница сада можете означити више ставки и преузети их заједно у једном ZIP архиву.</p>'
    END,
    body_en = CASE id
        WHEN '00000000-0000-0000-0000-000000000042' THEN '<p>You can now choose the income currency directly in the KPO book. The RSD amount is calculated using the NBS historical middle rate for the entry date.</p>'
        WHEN '00000000-0000-0000-0000-000000000043' THEN '<p>On the payment slips list, you can now select several slips and download them together in a single ZIP archive.</p>'
    END,
    body_ru = CASE id
        WHEN '00000000-0000-0000-0000-000000000042' THEN '<p>Теперь в книге КПО можно выбрать валюту дохода. Сумма в RSD рассчитывается по историческому среднему курсу НБС на дату записи.</p>'
        WHEN '00000000-0000-0000-0000-000000000043' THEN '<p>В списке платёжных поручений теперь можно выбрать несколько записей и скачать их одним ZIP-архивом.</p>'
    END,
    published_at = '2026-08-23T00:00:00Z'
WHERE id IN (
    '00000000-0000-0000-0000-000000000042',
    '00000000-0000-0000-0000-000000000043'
);
`,
		},
		{
			name: "044_add_kpo_rate_display_update",
			sql: `-- Publish the KPO currency/rate display improvement in all supported languages.
INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000045',
    'Побољшан приказ валуте и курса у КПО',
    '<p>У КПО је исправљен приказ избора валуте и тренутног курса НБС-а. Валута и курс су сада приказани јасније.</p>',
    'Improved currency and NBS rate display in KPO',
    '<p>Currency selection and the current NBS exchange rate in KPO are now displayed more clearly.</p>',
    'Улучшено отображение валюты и курса в КПО',
    '<p>В КПО исправлено отображение выбора валюты и текущего курса НБС. Теперь валюта и курс отображаются понятнее.</p>',
    '2026-08-26T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
`,
		},
		{
			name: "045_add_production_optimization_update",
			sql: `-- Publish the production optimization update in all supported languages.
INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000046',
    'Техничка оптимизација апликације',
    '<p>Апликација је технички оптимизована. Функције и изглед су остали непромењени, а систем сада ради брже и има бољи одзив. Уживајте у раду!</p>',
    'Technical application optimization',
    '<p>The application has been technically optimized. The features and interface remain unchanged, while the system now runs faster and responds more quickly. Enjoy using the app!</p>',
    'Техническая оптимизация приложения',
    '<p>Мы провели техническую оптимизацию приложения. Функции и интерфейс остались прежними, а система теперь работает быстрее и отзывчивее. Приятной работы!</p>',
    '2026-10-25T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
`,
		},
		{
			name: "046_add_kpo_original_amount_display_update",
			sql: `-- Publish the improved foreign-currency income display in all supported languages.
INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000047',
    'Побољшан приказ прихода у страној валути у КПО',
    '<p>У КПО је побољшан приказ прихода у страној валути. Уз износ у RSD сада се јасно приказују и оригинални износ и валута, док се у PDF-у КПО и даље приказује само износ у RSD.</p>',
    'Improved display of foreign-currency income in KPO',
    '<p>Foreign-currency income is now displayed more clearly in KPO. The original amount and currency are shown alongside the RSD amount, while the KPO PDF continues to include only the RSD amount.</p>',
    'Улучшено отображение доходов в иностранной валюте в КПО',
    '<p>В КПО улучшено отображение доходов в иностранной валюте. Рядом с суммой в RSD теперь отображаются исходная сумма и валюта, а в PDF КПО по-прежнему указывается только сумма в RSD.</p>',
    '2026-10-26T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
`,
		},
		{
			name: "047_add_bulk_slip_download_update",
			sql: `INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000048',
    'Преузимање уплатница за више предузетника',
    '<p>Уплатнице сада можете да преузмете одједном за више предузетника. Изаберите предузетнике на листи и одаберите „Преузми текуће“ или „Преузми аконтације“.</p>',
    'Download payment slips for multiple entrepreneurs',
    '<p>You can now download payment slips at once for several entrepreneurs. Select the entrepreneurs in the list and choose “Download current” or “Download advances”.</p>',
    'Скачивание платёжных документов для нескольких предпринимателей',
    '<p>Теперь можно скачать платёжные документы сразу для нескольких предпринимателей. Выберите предпринимателей в списке и нажмите «Скачать текущие» или «Скачать авансовые».</p>',
    '2026-11-14T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
`,
		},
		{
			name: "048_repair_advance_slip_year",
			sql: `UPDATE slip_records AS s
SET year = 2027
WHERE s.managed_entrepreneur_id IS NOT NULL
  AND s.advance = TRUE
  AND s.year = 2026
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+20[0-9]{2}\.') = 1
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+2027\.') = 1
  AND NOT EXISTS (
      SELECT 1
      FROM slip_records AS existing
      WHERE existing.managed_entrepreneur_id = s.managed_entrepreneur_id
        AND existing.advance = TRUE
        AND existing.year = 2027
  );

UPDATE slip_records AS s
SET year = 2027
WHERE s.entrepreneur_user_id IS NOT NULL
  AND s.advance = TRUE
  AND s.year = 2026
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+20[0-9]{2}\.') = 1
  AND regexp_count(s.purpose, '(?i)(^|[^[:alnum:]])(za|за)[[:space:]]+2027\.') = 1
  AND NOT EXISTS (
      SELECT 1
      FROM slip_records AS existing
      WHERE existing.entrepreneur_user_id = s.entrepreneur_user_id
        AND existing.advance = TRUE
        AND existing.year = 2027
  );

INSERT INTO app_updates (
    id, title_sr, body_sr, title_en, body_en, title_ru, body_ru, published_at
) VALUES (
    '00000000-0000-0000-0000-000000000049',
    'Исправка године аконтационих уплатница',
    '<p>Исправили смо грешку код увоза решења која садрже уплатнице за две пореске године. Привремене аконтационе уплатнице за 2027. годину могле су да буду сачуване као уплатнице за 2026. годину, па их преузимање аконтација за текућу 2027. годину није приказивало. Увоз сада чува аконтације према години из позива на број/сврхе плаћања, а историјски подаци су исправљени. Редовне уплатнице за 2026. годину нису промењене. Исто понашање важи и за предузетнике којима управља књиговођа и за самосталне предузетнике који увозе своје уплатнице.</p>',
    'Correction of advance payment slip years',
    '<p>We corrected an issue when importing decisions that contain payment slips for two tax years. Temporary advance slips for 2027 could be stored as 2026 slips, so current-year grouped advance downloads in 2027 could omit them. The importer now stores advances according to the year in the payment purpose, and historical records have been repaired. Regular 2026 slips are unchanged. The same behavior applies to accountant-managed entrepreneurs and standalone entrepreneur-user imports.</p>',
    'Исправление года авансовых платёжных документов',
    '<p>Мы исправили ошибку при импорте решений, содержащих платёжные документы за два налоговых года. Временные авансовые документы за 2027 год могли сохраняться как документы за 2026 год, поэтому группированная выгрузка авансов за текущий 2027 год могла их не показывать. Теперь импорт сохраняет авансы по году, указанному в назначении платежа, а исторические записи исправлены. Обычные документы за 2026 год не изменены. Одинаковое поведение действует для предпринимателей под управлением бухгалтера и для самостоятельного импорта предпринимателем-пользователем.</p>',
    '2026-11-15T00:00:00Z'
)
ON CONFLICT (id) DO NOTHING;
`,
		},
	}

	// Create migrations tracking table.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var exists bool
		err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name = $1)`, m.name).Scan(&exists)
		if err != nil {
			return fmt.Errorf("check migration %s: %w", m.name, err)
		}
		if exists {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("apply migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", m.name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations (name) VALUES ($1)`, m.name); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %s: %w", m.name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("record migration %s: %w", m.name, err)
		}
		log.Printf("migration applied: %s", m.name)
	}
	return nil
}

// loadOrGenerateSessionKeys loads HMAC and AES session keys from the app_settings
// table. If the keys are not present they are generated, persisted, and returned.
// This ensures sessions survive container restarts without requiring env vars.
func loadOrGenerateSessionKeys(db *sql.DB) (hashKey, blockKey []byte, err error) {
	rows, err := db.QueryContext(context.Background(),
		`SELECT key, value FROM app_settings WHERE key IN ('session_hash_key','session_block_key')`)
	if err != nil {
		return nil, nil, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()

	stored := make(map[string][]byte, 2)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, nil, fmt.Errorf("scan: %w", err)
		}
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return nil, nil, fmt.Errorf("decode stored key %s: %w", k, err)
		}
		stored[k] = b
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("rows: %w", err)
	}

	hashKey = stored["session_hash_key"]
	blockKey = stored["session_block_key"]

	if len(hashKey) == 0 || len(blockKey) == 0 {
		hashKey = make([]byte, 32)
		blockKey = make([]byte, 32)
		if _, err := rand.Read(hashKey); err != nil {
			return nil, nil, fmt.Errorf("generate hash key: %w", err)
		}
		if _, err := rand.Read(blockKey); err != nil {
			return nil, nil, fmt.Errorf("generate block key: %w", err)
		}
		_, err = db.ExecContext(context.Background(), `
			INSERT INTO app_settings (key, value) VALUES
				('session_hash_key',  $1),
				('session_block_key', $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
			base64.StdEncoding.EncodeToString(hashKey),
			base64.StdEncoding.EncodeToString(blockKey),
		)
		if err != nil {
			return nil, nil, fmt.Errorf("persist session keys: %w", err)
		}
		log.Println("session keys generated and persisted to DB")
	}

	return hashKey, blockKey, nil
}

// seedDefaultAccountant creates admin@localhost / pausal if no accountants exist.
func seedDefaultAccountant(repo *accountant.Repo) error {
	n, err := repo.Count(context.Background())
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}

	defaultEmail := os.Getenv("BUH_DEFAULT_EMAIL")
	defaultPassword := os.Getenv("BUH_DEFAULT_PASSWORD")
	if defaultEmail == "" || defaultPassword == "" {
		if os.Getenv("BUH_REQUIRE_EXPLICIT_ADMIN") == "true" {
			return fmt.Errorf("BUH_DEFAULT_EMAIL and BUH_DEFAULT_PASSWORD are required when the database has no accountants")
		}
		if defaultEmail == "" {
			defaultEmail = "admin@localhost"
		}
		if defaultPassword == "" {
			defaultPassword = "pausal"
		}
	}

	if _, err := repo.Create(context.Background(), defaultEmail, defaultPassword); err != nil {
		return fmt.Errorf("create default accountant: %w", err)
	}
	log.Printf("WARNING: no accountants found — created default accountant email=%s; change this immediately", defaultEmail)
	return nil
}
