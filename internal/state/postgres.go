package state

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/lib/pq"
)

// PostgresStore implements StateStore backed by Postgres. Neon works with this
// through a normal DATABASE_URL connection string.
type PostgresStore struct {
	db *sql.DB
}

const postgresOperationTimeout = 30 * time.Second

func postgresContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), postgresOperationTimeout)
}

func NewPostgresStore(databaseURL string) (*PostgresStore, error) {
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if err := migratePostgres(db); err != nil {
		db.Close()
		return nil, err
	}
	return &PostgresStore{db: db}, nil
}

func migratePostgres(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sync_state (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS product_stock (
			product_id TEXT PRIMARY KEY,
			quantity   INTEGER NOT NULL,
			updated_at TIMESTAMPTZ DEFAULT now()
		)`,
		`CREATE TABLE IF NOT EXISTS record_hashes (
			record_id TEXT PRIMARY KEY,
			hash      TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS customer_status (
			customer_id TEXT PRIMARY KEY,
			status      TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS oauth_tokens (
			id            INTEGER PRIMARY KEY CHECK (id = 1),
			access_token  TEXT NOT NULL,
			refresh_token TEXT NOT NULL,
			updated_at    TIMESTAMPTZ DEFAULT now()
		)`,
		`CREATE TABLE IF NOT EXISTS sync_runs (
			id           BIGSERIAL PRIMARY KEY,
			triggered_by TEXT NOT NULL,
			status       TEXT NOT NULL,
			started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
			finished_at  TIMESTAMPTZ,
			error        TEXT
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS sync_runs_one_running_idx
			ON sync_runs (status)
			WHERE status = 'running'`,
		`CREATE TABLE IF NOT EXISTS sync_summaries (
			run_id             BIGINT PRIMARY KEY,
			customers_total    INTEGER NOT NULL DEFAULT 0,
			customers_upserted INTEGER NOT NULL DEFAULT 0,
			customers_unchanged INTEGER NOT NULL DEFAULT 0,
			customer_errors    INTEGER NOT NULL DEFAULT 0,
			products_total     INTEGER NOT NULL DEFAULT 0,
			products_upserted  INTEGER NOT NULL DEFAULT 0,
			products_unchanged INTEGER NOT NULL DEFAULT 0,
			product_errors     INTEGER NOT NULL DEFAULT 0,
			stock_events       INTEGER NOT NULL DEFAULT 0,
			contacts_fetched   INTEGER NOT NULL DEFAULT 0,
			orders_fetched     INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS whatsapp_messages (
			id                 BIGSERIAL PRIMARY KEY,
			phone              TEXT NOT NULL,
			template_name      TEXT NOT NULL,
			status             TEXT NOT NULL,
			message_id         TEXT,
			sent_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
			attio_record_id    TEXT,
			customer_name      TEXT,
			direction          TEXT NOT NULL DEFAULT 'outbound',
			body               TEXT,
			media_url          TEXT,
			workflow_key       TEXT,
			segment            TEXT,
			intent             TEXT,
			twilio_message_sid TEXT,
			error_message      TEXT,
			created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
			delivered_at       TIMESTAMPTZ,
			read_at            TIMESTAMPTZ
		)`,
		`CREATE TABLE IF NOT EXISTS processed_events (
			event_key    TEXT PRIMARY KEY,
			processed_at TIMESTAMPTZ NOT NULL
		)`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS attio_record_id TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS customer_name TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS direction TEXT NOT NULL DEFAULT 'outbound'`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS body TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS media_url TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS workflow_key TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS segment TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS intent TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS twilio_message_sid TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS error_message TEXT`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT now()`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now()`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS delivered_at TIMESTAMPTZ`,
		`ALTER TABLE whatsapp_messages ADD COLUMN IF NOT EXISTS read_at TIMESTAMPTZ`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) GetLastSyncTime() (time.Time, error) {
	var val string
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx, `SELECT value FROM sync_state WHERE key = 'last_sync_time'`).Scan(&val)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, val)
}

func (s *PostgresStore) SetLastSyncTime(t time.Time) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sync_state (key, value) VALUES ('last_sync_time', $1)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		t.Format(time.RFC3339),
	)
	return err
}

func (s *PostgresStore) GetProductStock(productID string) (int, error) {
	var qty int
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx, `SELECT quantity FROM product_stock WHERE product_id = $1`, productID).Scan(&qty)
	if err == sql.ErrNoRows {
		return -1, nil
	}
	return qty, err
}

func (s *PostgresStore) SetProductStock(productID string, qty int) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO product_stock (product_id, quantity) VALUES ($1, $2)
		 ON CONFLICT(product_id) DO UPDATE SET quantity = excluded.quantity, updated_at = now()`,
		productID,
		qty,
	)
	return err
}

func (s *PostgresStore) GetProductStocks(productIDs []string) (map[string]int, error) {
	stocks := make(map[string]int)
	if len(productIDs) == 0 {
		return stocks, nil
	}

	ctx, cancel := postgresContext()
	defer cancel()
	rows, err := s.db.QueryContext(ctx,
		`SELECT product_id, quantity
		   FROM product_stock
		  WHERE product_id = ANY($1::text[])`,
		pq.Array(productIDs),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var productID string
		var quantity int
		if err := rows.Scan(&productID, &quantity); err != nil {
			return nil, err
		}
		stocks[productID] = quantity
	}
	return stocks, rows.Err()
}

func (s *PostgresStore) SetProductStocks(stocks map[string]int) error {
	if len(stocks) == 0 {
		return nil
	}

	productIDs := make([]string, 0, len(stocks))
	quantities := make([]int, 0, len(stocks))
	for productID, quantity := range stocks {
		productIDs = append(productIDs, productID)
		quantities = append(quantities, quantity)
	}

	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO product_stock (product_id, quantity)
		 SELECT product_id, quantity
		   FROM unnest($1::text[], $2::int[]) AS input(product_id, quantity)
		  WHERE product_id <> ''
		 ON CONFLICT(product_id) DO UPDATE
		    SET quantity = excluded.quantity,
		        updated_at = now()`,
		pq.Array(productIDs),
		pq.Array(quantities),
	)
	return err
}

func (s *PostgresStore) GetOAuthTokens() (string, string, error) {
	var access, refresh string
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx, `SELECT access_token, refresh_token FROM oauth_tokens WHERE id = 1`).Scan(&access, &refresh)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return access, refresh, err
}

func (s *PostgresStore) SetOAuthTokens(accessToken, refreshToken string) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_tokens (id, access_token, refresh_token) VALUES (1, $1, $2)
		 ON CONFLICT(id) DO UPDATE SET access_token = excluded.access_token,
		                               refresh_token = excluded.refresh_token,
		                               updated_at = now()`,
		accessToken,
		refreshToken,
	)
	return err
}

func (s *PostgresStore) GetRecordHash(recordID string) (string, error) {
	var hash string
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx, `SELECT hash FROM record_hashes WHERE record_id = $1`, recordID).Scan(&hash)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return hash, err
}

func (s *PostgresStore) SetRecordHash(recordID string, hash string) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO record_hashes (record_id, hash) VALUES ($1, $2)
		 ON CONFLICT(record_id) DO UPDATE SET hash = excluded.hash`,
		recordID,
		hash,
	)
	return err
}

func (s *PostgresStore) GetAllRecordHashes() (map[string]string, error) {
	ctx, cancel := postgresContext()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT record_id, hash FROM record_hashes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := make(map[string]string)
	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return nil, err
		}
		hashes[id] = hash
	}
	return hashes, rows.Err()
}

func (s *PostgresStore) SetRecordHashes(hashes map[string]string) error {
	if len(hashes) == 0 {
		return nil
	}
	ids := make([]string, 0, len(hashes))
	vals := make([]string, 0, len(hashes))
	for id, hash := range hashes {
		ids = append(ids, id)
		vals = append(vals, hash)
	}
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO record_hashes (record_id, hash)
		 SELECT record_id, hash
		   FROM unnest($1::text[], $2::text[]) AS input(record_id, hash)
		 ON CONFLICT(record_id) DO UPDATE SET hash = excluded.hash`,
		pq.Array(ids), pq.Array(vals),
	)
	return err
}

func (s *PostgresStore) GetCustomerStatus(customerID string) (string, error) {
	var status string
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx, `SELECT status FROM customer_status WHERE customer_id = $1`, customerID).Scan(&status)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return status, err
}

func (s *PostgresStore) SetCustomerStatus(customerID string, status string) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO customer_status (customer_id, status) VALUES ($1, $2)
		 ON CONFLICT(customer_id) DO UPDATE SET status = excluded.status`,
		customerID,
		status,
	)
	return err
}

func (s *PostgresStore) GetAllCustomerStatuses() (map[string]string, error) {
	ctx, cancel := postgresContext()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT customer_id, status FROM customer_status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	statuses := make(map[string]string)
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return nil, err
		}
		statuses[id] = status
	}
	return statuses, rows.Err()
}

func (s *PostgresStore) SetCustomerStatuses(statuses map[string]string) error {
	if len(statuses) == 0 {
		return nil
	}
	ids := make([]string, 0, len(statuses))
	vals := make([]string, 0, len(statuses))
	for id, status := range statuses {
		ids = append(ids, id)
		vals = append(vals, status)
	}
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO customer_status (customer_id, status)
		 SELECT customer_id, status
		   FROM unnest($1::text[], $2::text[]) AS input(customer_id, status)
		 ON CONFLICT(customer_id) DO UPDATE SET status = excluded.status`,
		pq.Array(ids), pq.Array(vals),
	)
	return err
}

func (s *PostgresStore) GetSyncRunStatus() (SyncRunStatus, error) {
	var status SyncRunStatus
	ctx, cancel := postgresContext()
	defer cancel()
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COUNT(*) FILTER (WHERE status = 'succeeded'),
		        COUNT(*) FILTER (WHERE status = 'failed')
		   FROM sync_runs`,
	).Scan(&status.RunsStarted, &status.RunsSucceeded, &status.RunsFailed); err != nil {
		return status, err
	}

	var runStatus string
	var finishedAt sql.NullTime
	var errText sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id,
		        triggered_by,
		        status,
		        started_at,
		        finished_at,
		        error
		   FROM sync_runs
		  ORDER BY id DESC
		  LIMIT 1`,
	).Scan(&status.LastRunID, &status.LastTriggeredBy, &runStatus, &status.LastStartedAt, &finishedAt, &errText)
	if err == sql.ErrNoRows {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	status.Running = runStatus == "running"
	if errText.Valid {
		status.LastError = errText.String
	}
	if finishedAt.Valid {
		status.LastFinishedAt = finishedAt.Time
		status.LastDuration = status.LastFinishedAt.Sub(status.LastStartedAt).String()
	}
	return status, nil
}

func (s *PostgresStore) StartSyncRun(triggeredBy string) (int64, error) {
	now := time.Now().UTC()
	ctx, cancel := postgresContext()
	defer cancel()
	if _, err := s.db.ExecContext(ctx,
		`UPDATE sync_runs
		    SET status = 'failed',
		        finished_at = $1,
		        error = 'sync interrupted before completion'
		  WHERE status = 'running'
		    AND started_at < $2`,
		now,
		now.Add(-staleSyncRunAfter),
	); err != nil {
		return 0, err
	}

	var runID int64
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO sync_runs (triggered_by, status, started_at)
		 VALUES ($1, 'running', $2)
		 RETURNING id`,
		triggeredBy,
		now,
	).Scan(&runID)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, ErrSyncAlreadyRunning
		}
		return 0, err
	}
	return runID, nil
}

func (s *PostgresStore) FinishSyncRun(runID int64, errText string) error {
	status := "succeeded"
	if errText != "" {
		status = "failed"
	}
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`UPDATE sync_runs
		    SET status = $1, finished_at = $2, error = $3
		  WHERE id = $4`,
		status,
		time.Now().UTC(),
		nullString(errText),
		runID,
	)
	return err
}

func (s *PostgresStore) SaveSyncSummary(runID int64, summary SyncSummaryData) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sync_summaries (run_id, customers_total, customers_upserted, customers_unchanged, customer_errors, products_total, products_upserted, products_unchanged, product_errors, stock_events, contacts_fetched, orders_fetched)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		 ON CONFLICT(run_id) DO UPDATE SET
			customers_total=excluded.customers_total, customers_upserted=excluded.customers_upserted,
			customers_unchanged=excluded.customers_unchanged, customer_errors=excluded.customer_errors,
			products_total=excluded.products_total, products_upserted=excluded.products_upserted,
			products_unchanged=excluded.products_unchanged, product_errors=excluded.product_errors,
			stock_events=excluded.stock_events, contacts_fetched=excluded.contacts_fetched,
			orders_fetched=excluded.orders_fetched`,
		runID, summary.CustomersTotal, summary.CustomersUpserted, summary.CustomersUnchanged, summary.CustomerErrors,
		summary.ProductsTotal, summary.ProductsUpserted, summary.ProductsUnchanged, summary.ProductErrors,
		summary.StockEvents, summary.ContactsFetched, summary.OrdersFetched,
	)
	return err
}

func (s *PostgresStore) GetLatestSyncSummary() (*SyncSummaryData, error) {
	var d SyncSummaryData
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx,
		`SELECT run_id, customers_total, customers_upserted, customers_unchanged, customer_errors,
		        products_total, products_upserted, products_unchanged, product_errors,
		        stock_events, contacts_fetched, orders_fetched
		   FROM sync_summaries ORDER BY run_id DESC LIMIT 1`,
	).Scan(&d.RunID, &d.CustomersTotal, &d.CustomersUpserted, &d.CustomersUnchanged, &d.CustomerErrors,
		&d.ProductsTotal, &d.ProductsUpserted, &d.ProductsUnchanged, &d.ProductErrors,
		&d.StockEvents, &d.ContactsFetched, &d.OrdersFetched)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *PostgresStore) GetRecentSyncRuns(limit int) ([]SyncRunRecord, error) {
	ctx, cancel := postgresContext()
	defer cancel()
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, triggered_by, status, started_at, finished_at, error
		   FROM sync_runs ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []SyncRunRecord
	for rows.Next() {
		var r SyncRunRecord
		var finishedAt sql.NullTime
		var errText sql.NullString
		if err := rows.Scan(&r.ID, &r.TriggeredBy, &r.Status, &r.StartedAt, &finishedAt, &errText); err != nil {
			return nil, err
		}
		if finishedAt.Valid {
			r.FinishedAt = finishedAt.Time
		}
		if errText.Valid {
			r.Error = errText.String
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func (s *PostgresStore) RecordWhatsAppMessage(phone, templateName, status, messageID string) error {
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO whatsapp_messages (phone, template_name, status, message_id) VALUES ($1, $2, $3, $4)`,
		phone, templateName, status, messageID,
	)
	return err
}

func (s *PostgresStore) GetWhatsAppStats() (WhatsAppStats, error) {
	var stats WhatsAppStats
	ctx, cancel := postgresContext()
	defer cancel()
	err := s.db.QueryRowContext(ctx,
		`SELECT
			COUNT(*) FILTER (WHERE status = 'sent'),
			COUNT(*) FILTER (WHERE status = 'skipped'),
			COUNT(*) FILTER (WHERE status = 'failed'),
			COUNT(DISTINCT phone) FILTER (WHERE status = 'sent')
		 FROM whatsapp_messages`,
	).Scan(&stats.TotalSent, &stats.TotalSkipped, &stats.TotalFailed, &stats.UniquePhones)
	return stats, err
}

func (s *PostgresStore) GetRecentWhatsAppMessages(limit int) ([]WhatsAppMessage, error) {
	ctx, cancel := postgresContext()
	defer cancel()
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, phone, template_name, status, COALESCE(message_id, ''), sent_at
		   FROM whatsapp_messages ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []WhatsAppMessage
	for rows.Next() {
		var m WhatsAppMessage
		if err := rows.Scan(&m.ID, &m.Phone, &m.TemplateName, &m.Status, &m.MessageID, &m.SentAt); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (s *PostgresStore) RecordWhatsAppMessageLog(msg WhatsAppMessageLog) (int64, error) {
	now := time.Now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = msg.CreatedAt
	}
	if msg.Direction == "" {
		msg.Direction = "outbound"
	}
	if msg.Status == "" {
		msg.Status = "received"
	}
	templateName := msg.WorkflowKey
	if templateName == "" {
		templateName = msg.Intent
	}
	if templateName == "" {
		templateName = "whatsapp_crm"
	}
	messageID := firstNonBlankState(msg.MessageID, msg.TwilioMessageSID)

	ctx, cancel := postgresContext()
	defer cancel()
	var id int64
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO whatsapp_messages (
			phone, template_name, status, message_id, sent_at,
			attio_record_id, customer_name, direction, body, media_url,
			workflow_key, segment, intent, twilio_message_sid, error_message,
			created_at, updated_at, delivered_at, read_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		RETURNING id`,
		msg.Phone,
		templateName,
		msg.Status,
		nullString(messageID),
		msg.CreatedAt,
		nullString(msg.AttioRecordID),
		nullString(msg.CustomerName),
		msg.Direction,
		nullString(msg.Body),
		nullString(msg.MediaURL),
		nullString(msg.WorkflowKey),
		nullString(msg.Segment),
		nullString(msg.Intent),
		nullString(msg.TwilioMessageSID),
		nullString(msg.ErrorMessage),
		msg.CreatedAt,
		msg.UpdatedAt,
		nullTime(msg.DeliveredAt),
		nullTime(msg.ReadAt),
	).Scan(&id)
	return id, err
}

func (s *PostgresStore) UpdateWhatsAppMessageStatus(messageSID, status, errorMessage string, deliveredAt, readAt *time.Time) error {
	if messageSID == "" {
		return nil
	}
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`UPDATE whatsapp_messages
		    SET status = COALESCE(NULLIF($1, ''), status),
		        error_message = COALESCE(NULLIF($2, ''), error_message),
		        delivered_at = COALESCE($3, delivered_at),
		        read_at = COALESCE($4, read_at),
		        updated_at = $5
		  WHERE twilio_message_sid = $6 OR message_id = $6`,
		status,
		errorMessage,
		nullableTimePtr(deliveredAt),
		nullableTimePtr(readAt),
		time.Now().UTC(),
		messageSID,
	)
	return err
}

func (s *PostgresStore) FindWhatsAppMessageBySID(messageSID string) (*WhatsAppMessageLog, error) {
	if messageSID == "" {
		return nil, nil
	}
	ctx, cancel := postgresContext()
	defer cancel()
	row := s.db.QueryRowContext(ctx,
		`SELECT id,
		        attio_record_id,
		        customer_name,
		        phone,
		        direction,
		        body,
		        media_url,
		        workflow_key,
		        segment,
		        intent,
		        twilio_message_sid,
		        message_id,
		        status,
		        error_message,
		        created_at,
		        updated_at,
		        delivered_at,
		        read_at
		   FROM whatsapp_messages
		  WHERE twilio_message_sid = $1 OR message_id = $1
		  ORDER BY id DESC
		  LIMIT 1`,
		messageSID,
	)
	msg, err := scanPostgresWhatsAppMessageLog(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return msg, err
}

func (s *PostgresStore) LastOutboundWhatsAppSentAt(phone string, workflowKeys []string) (time.Time, error) {
	ctx, cancel := postgresContext()
	defer cancel()

	var latest sql.NullTime
	if len(workflowKeys) == 0 {
		err := s.db.QueryRowContext(ctx,
			`SELECT MAX(created_at)
			   FROM whatsapp_messages
			  WHERE phone = $1
			    AND direction = 'outbound'
			    AND status NOT IN ('failed', 'skipped')`,
			phone,
		).Scan(&latest)
		if err != nil {
			return time.Time{}, err
		}
	} else {
		err := s.db.QueryRowContext(ctx,
			`SELECT MAX(created_at)
			   FROM whatsapp_messages
			  WHERE phone = $1
			    AND direction = 'outbound'
			    AND status NOT IN ('failed', 'skipped')
			    AND workflow_key = ANY($2::text[])`,
			phone,
			pq.Array(workflowKeys),
		).Scan(&latest)
		if err != nil {
			return time.Time{}, err
		}
	}
	if !latest.Valid {
		return time.Time{}, nil
	}
	return latest.Time, nil
}

func (s *PostgresStore) HasProcessedEvent(key string, within time.Duration) (bool, error) {
	if key == "" {
		return false, nil
	}
	ctx, cancel := postgresContext()
	defer cancel()
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM processed_events WHERE event_key = $1 AND processed_at >= $2`,
		key,
		time.Now().UTC().Add(-within),
	).Scan(&count)
	return count > 0, err
}

func (s *PostgresStore) MarkProcessedEvent(key string) error {
	if key == "" {
		return nil
	}
	ctx, cancel := postgresContext()
	defer cancel()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO processed_events (event_key, processed_at) VALUES ($1, $2)
		 ON CONFLICT(event_key) DO UPDATE SET processed_at = excluded.processed_at`,
		key,
		time.Now().UTC(),
	)
	return err
}

func (s *PostgresStore) GetCustomerStatusCounts() (map[string]int, error) {
	ctx, cancel := postgresContext()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM customer_status GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		counts[status] = count
	}
	return counts, rows.Err()
}

func (s *PostgresStore) Close() error {
	return s.db.Close()
}

func scanPostgresWhatsAppMessageLog(row rowScanner) (*WhatsAppMessageLog, error) {
	var msg WhatsAppMessageLog
	var attioRecordID, customerName, body, mediaURL, workflowKey, segment, intent, twilioSID, messageID, errorMessage sql.NullString
	var direction sql.NullString
	var createdAt, updatedAt time.Time
	var deliveredAt, readAt sql.NullTime
	if err := row.Scan(
		&msg.ID,
		&attioRecordID,
		&customerName,
		&msg.Phone,
		&direction,
		&body,
		&mediaURL,
		&workflowKey,
		&segment,
		&intent,
		&twilioSID,
		&messageID,
		&msg.Status,
		&errorMessage,
		&createdAt,
		&updatedAt,
		&deliveredAt,
		&readAt,
	); err != nil {
		return nil, err
	}
	msg.AttioRecordID = attioRecordID.String
	msg.CustomerName = customerName.String
	msg.Direction = direction.String
	msg.Body = body.String
	msg.MediaURL = mediaURL.String
	msg.WorkflowKey = workflowKey.String
	msg.Segment = segment.String
	msg.Intent = intent.String
	msg.TwilioMessageSID = twilioSID.String
	msg.MessageID = messageID.String
	msg.ErrorMessage = errorMessage.String
	msg.CreatedAt = createdAt
	msg.UpdatedAt = updatedAt
	if deliveredAt.Valid {
		msg.DeliveredAt = deliveredAt.Time
	}
	if readAt.Valid {
		msg.ReadAt = readAt.Time
	}
	return &msg, nil
}

func isUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && string(pqErr.Code) == "23505"
}
