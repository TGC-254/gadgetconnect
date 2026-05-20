package state

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var ErrSyncAlreadyRunning = errors.New("sync already running")

const staleSyncRunAfter = 4 * time.Hour

type SyncRunStatus struct {
	Running         bool      `json:"running"`
	LastRunID       int64     `json:"last_run_id,omitempty"`
	LastStartedAt   time.Time `json:"last_started_at,omitempty"`
	LastFinishedAt  time.Time `json:"last_finished_at,omitempty"`
	LastDuration    string    `json:"last_duration,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
	LastTriggeredBy string    `json:"last_triggered_by,omitempty"`
	RunsStarted     int       `json:"runs_started"`
	RunsSucceeded   int       `json:"runs_succeeded"`
	RunsFailed      int       `json:"runs_failed"`
}

// SyncSummaryData holds the results of a sync run for dashboard display.
type SyncSummaryData struct {
	RunID              int64  `json:"run_id"`
	CustomersTotal     int    `json:"customers_total"`
	CustomersUpserted  int    `json:"customers_upserted"`
	CustomersUnchanged int    `json:"customers_unchanged"`
	CustomerErrors     int    `json:"customer_errors"`
	ProductsTotal      int    `json:"products_total"`
	ProductsUpserted   int    `json:"products_upserted"`
	ProductsUnchanged  int    `json:"products_unchanged"`
	ProductErrors      int    `json:"product_errors"`
	StockEvents        int    `json:"stock_events"`
	ContactsFetched    int    `json:"contacts_fetched"`
	OrdersFetched      int    `json:"orders_fetched"`
}

// WhatsAppMessage records a sent WhatsApp message for reach tracking.
type WhatsAppMessage struct {
	ID           int64     `json:"id"`
	Phone        string    `json:"phone"`
	TemplateName string    `json:"template_name"`
	Status       string    `json:"status"`
	MessageID    string    `json:"message_id"`
	SentAt       time.Time `json:"sent_at"`
}

// WhatsAppStats holds aggregate stats about WhatsApp message delivery.
type WhatsAppStats struct {
	TotalSent    int `json:"total_sent"`
	TotalSkipped int `json:"total_skipped"`
	TotalFailed  int `json:"total_failed"`
	UniquePhones int `json:"unique_phones"`
}

// SyncRunRecord holds a single sync run entry for the run history.
type SyncRunRecord struct {
	ID          int64     `json:"id"`
	TriggeredBy string    `json:"triggered_by"`
	Status      string    `json:"status"`
	StartedAt   time.Time `json:"started_at"`
	FinishedAt  time.Time `json:"finished_at,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// StateStore abstracts sync state persistence so the SQLite
// implementation can be swapped for tests or other backends.
type StateStore interface {
	GetLastSyncTime() (time.Time, error)
	SetLastSyncTime(t time.Time) error
	GetProductStock(productID string) (int, error)
	SetProductStock(productID string, qty int) error
	GetOAuthTokens() (accessToken, refreshToken string, err error)
	SetOAuthTokens(accessToken, refreshToken string) error
	GetRecordHash(recordID string) (string, error)
	SetRecordHash(recordID string, hash string) error
	GetAllRecordHashes() (map[string]string, error)
	SetRecordHashes(hashes map[string]string) error
	GetCustomerStatus(customerID string) (string, error)
	SetCustomerStatus(customerID string, status string) error
	GetAllCustomerStatuses() (map[string]string, error)
	SetCustomerStatuses(statuses map[string]string) error
	GetSyncRunStatus() (SyncRunStatus, error)
	StartSyncRun(triggeredBy string) (int64, error)
	FinishSyncRun(runID int64, errText string) error
	SaveSyncSummary(runID int64, summary SyncSummaryData) error
	GetLatestSyncSummary() (*SyncSummaryData, error)
	GetRecentSyncRuns(limit int) ([]SyncRunRecord, error)
	RecordWhatsAppMessage(phone, templateName, status, messageID string) error
	GetWhatsAppStats() (WhatsAppStats, error)
	GetRecentWhatsAppMessages(limit int) ([]WhatsAppMessage, error)
	GetCustomerStatusCounts() (map[string]int, error)
	Close() error
}

func NewStore(databaseURL, sqlitePath string) (StateStore, error) {
	if databaseURL != "" {
		return NewPostgresStore(databaseURL)
	}
	return NewSQLiteStore(sqlitePath)
}

// SQLiteStore implements StateStore backed by a local SQLite database.
type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, err
	}

	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}

	return &SQLiteStore{db: db}, nil
}

func migrate(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sync_state (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS product_stock (
			product_id TEXT PRIMARY KEY,
			quantity   INTEGER NOT NULL,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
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
			updated_at    DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS sync_runs (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			triggered_by TEXT NOT NULL,
			status       TEXT NOT NULL,
			started_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			finished_at  DATETIME,
			error        TEXT
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS sync_runs_one_running_idx
			ON sync_runs (status)
			WHERE status = 'running'`,
		`CREATE TABLE IF NOT EXISTS sync_summaries (
			run_id             INTEGER PRIMARY KEY,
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
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			phone         TEXT NOT NULL,
			template_name TEXT NOT NULL,
			status        TEXT NOT NULL,
			message_id    TEXT,
			sent_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) GetLastSyncTime() (time.Time, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM sync_state WHERE key = 'last_sync_time'`).Scan(&val)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, val)
}

func (s *SQLiteStore) SetLastSyncTime(t time.Time) error {
	_, err := s.db.Exec(
		`INSERT INTO sync_state (key, value) VALUES ('last_sync_time', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		t.Format(time.RFC3339),
	)
	return err
}

func (s *SQLiteStore) GetProductStock(productID string) (int, error) {
	var qty int
	err := s.db.QueryRow(`SELECT quantity FROM product_stock WHERE product_id = ?`, productID).Scan(&qty)
	if err == sql.ErrNoRows {
		return -1, nil // -1 signals "never seen before"
	}
	return qty, err
}

func (s *SQLiteStore) SetProductStock(productID string, qty int) error {
	_, err := s.db.Exec(
		`INSERT INTO product_stock (product_id, quantity) VALUES (?, ?)
		 ON CONFLICT(product_id) DO UPDATE SET quantity = excluded.quantity, updated_at = CURRENT_TIMESTAMP`,
		productID, qty,
	)
	return err
}

func (s *SQLiteStore) GetRecordHash(recordID string) (string, error) {
	var hash string
	err := s.db.QueryRow(`SELECT hash FROM record_hashes WHERE record_id = ?`, recordID).Scan(&hash)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return hash, err
}

func (s *SQLiteStore) SetRecordHash(recordID string, hash string) error {
	_, err := s.db.Exec(
		`INSERT INTO record_hashes (record_id, hash) VALUES (?, ?)
		 ON CONFLICT(record_id) DO UPDATE SET hash = excluded.hash`,
		recordID, hash,
	)
	return err
}

func (s *SQLiteStore) GetAllRecordHashes() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT record_id, hash FROM record_hashes`)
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

func (s *SQLiteStore) SetRecordHashes(hashes map[string]string) error {
	if len(hashes) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(
		`INSERT INTO record_hashes (record_id, hash) VALUES (?, ?)
		 ON CONFLICT(record_id) DO UPDATE SET hash = excluded.hash`,
	)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, hash := range hashes {
		if _, err := stmt.Exec(id, hash); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) GetCustomerStatus(customerID string) (string, error) {
	var status string
	err := s.db.QueryRow(`SELECT status FROM customer_status WHERE customer_id = ?`, customerID).Scan(&status)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return status, err
}

func (s *SQLiteStore) SetCustomerStatus(customerID string, status string) error {
	_, err := s.db.Exec(
		`INSERT INTO customer_status (customer_id, status) VALUES (?, ?)
		 ON CONFLICT(customer_id) DO UPDATE SET status = excluded.status`,
		customerID, status,
	)
	return err
}

func (s *SQLiteStore) GetAllCustomerStatuses() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT customer_id, status FROM customer_status`)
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

func (s *SQLiteStore) SetCustomerStatuses(statuses map[string]string) error {
	if len(statuses) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(
		`INSERT INTO customer_status (customer_id, status) VALUES (?, ?)
		 ON CONFLICT(customer_id) DO UPDATE SET status = excluded.status`,
	)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, status := range statuses {
		if _, err := stmt.Exec(id, status); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) GetSyncRunStatus() (SyncRunStatus, error) {
	var status SyncRunStatus
	if err := s.db.QueryRow(
		`SELECT COUNT(*),
		        COALESCE(SUM(CASE WHEN status = 'succeeded' THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0)
		   FROM sync_runs`,
	).Scan(&status.RunsStarted, &status.RunsSucceeded, &status.RunsFailed); err != nil {
		return status, err
	}

	var runStatus, startedAt, finishedAt, errText string
	err := s.db.QueryRow(
		`SELECT id,
		        triggered_by,
		        status,
		        strftime('%Y-%m-%dT%H:%M:%SZ', started_at),
		        COALESCE(strftime('%Y-%m-%dT%H:%M:%SZ', finished_at), ''),
		        COALESCE(error, '')
		   FROM sync_runs
		  ORDER BY id DESC
		  LIMIT 1`,
	).Scan(&status.LastRunID, &status.LastTriggeredBy, &runStatus, &startedAt, &finishedAt, &errText)
	if err == sql.ErrNoRows {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	status.Running = runStatus == "running"
	status.LastError = errText
	status.LastStartedAt, _ = time.Parse(time.RFC3339, startedAt)
	if finishedAt != "" {
		status.LastFinishedAt, _ = time.Parse(time.RFC3339, finishedAt)
		status.LastDuration = status.LastFinishedAt.Sub(status.LastStartedAt).String()
	}
	return status, nil
}

func (s *SQLiteStore) StartSyncRun(triggeredBy string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	staleBefore := now.Add(-staleSyncRunAfter).Format(time.RFC3339)
	if _, err := tx.Exec(
		`UPDATE sync_runs
		    SET status = 'failed',
		        finished_at = ?,
		        error = 'sync interrupted before completion'
		  WHERE status = 'running'
		    AND started_at < ?`,
		now.Format(time.RFC3339),
		staleBefore,
	); err != nil {
		return 0, err
	}

	var running int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sync_runs WHERE status = 'running'`).Scan(&running); err != nil {
		return 0, err
	}
	if running > 0 {
		return 0, ErrSyncAlreadyRunning
	}

	res, err := tx.Exec(
		`INSERT INTO sync_runs (triggered_by, status, started_at) VALUES (?, 'running', ?)`,
		triggeredBy,
		now.Format(time.RFC3339),
	)
	if err != nil {
		if isSQLiteUniqueConstraint(err) {
			return 0, ErrSyncAlreadyRunning
		}
		return 0, err
	}
	runID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return runID, nil
}

func (s *SQLiteStore) FinishSyncRun(runID int64, errText string) error {
	status := "succeeded"
	if errText != "" {
		status = "failed"
	}
	_, err := s.db.Exec(
		`UPDATE sync_runs
		    SET status = ?, finished_at = ?, error = ?
		  WHERE id = ?`,
		status,
		time.Now().UTC().Format(time.RFC3339),
		nullString(errText),
		runID,
	)
	return err
}

func (s *SQLiteStore) GetOAuthTokens() (string, string, error) {
	var access, refresh string
	err := s.db.QueryRow(`SELECT access_token, refresh_token FROM oauth_tokens WHERE id = 1`).Scan(&access, &refresh)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return access, refresh, err
}

func (s *SQLiteStore) SetOAuthTokens(accessToken, refreshToken string) error {
	_, err := s.db.Exec(
		`INSERT INTO oauth_tokens (id, access_token, refresh_token) VALUES (1, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET access_token = excluded.access_token,
		                               refresh_token = excluded.refresh_token,
		                               updated_at = CURRENT_TIMESTAMP`,
		accessToken, refreshToken,
	)
	return err
}

func (s *SQLiteStore) SaveSyncSummary(runID int64, summary SyncSummaryData) error {
	_, err := s.db.Exec(
		`INSERT INTO sync_summaries (run_id, customers_total, customers_upserted, customers_unchanged, customer_errors, products_total, products_upserted, products_unchanged, product_errors, stock_events, contacts_fetched, orders_fetched)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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

func (s *SQLiteStore) GetLatestSyncSummary() (*SyncSummaryData, error) {
	var d SyncSummaryData
	err := s.db.QueryRow(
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

func (s *SQLiteStore) GetRecentSyncRuns(limit int) ([]SyncRunRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, triggered_by, status,
		        strftime('%Y-%m-%dT%H:%M:%SZ', started_at),
		        COALESCE(strftime('%Y-%m-%dT%H:%M:%SZ', finished_at), ''),
		        COALESCE(error, '')
		   FROM sync_runs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []SyncRunRecord
	for rows.Next() {
		var r SyncRunRecord
		var startedAt, finishedAt, errText string
		if err := rows.Scan(&r.ID, &r.TriggeredBy, &r.Status, &startedAt, &finishedAt, &errText); err != nil {
			return nil, err
		}
		r.StartedAt, _ = time.Parse(time.RFC3339, startedAt)
		if finishedAt != "" {
			r.FinishedAt, _ = time.Parse(time.RFC3339, finishedAt)
		}
		r.Error = errText
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func (s *SQLiteStore) RecordWhatsAppMessage(phone, templateName, status, messageID string) error {
	_, err := s.db.Exec(
		`INSERT INTO whatsapp_messages (phone, template_name, status, message_id) VALUES (?, ?, ?, ?)`,
		phone, templateName, status, messageID,
	)
	return err
}

func (s *SQLiteStore) GetWhatsAppStats() (WhatsAppStats, error) {
	var stats WhatsAppStats
	err := s.db.QueryRow(
		`SELECT
			COALESCE(SUM(CASE WHEN status = 'sent' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'skipped' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT CASE WHEN status = 'sent' THEN phone END)
		 FROM whatsapp_messages`,
	).Scan(&stats.TotalSent, &stats.TotalSkipped, &stats.TotalFailed, &stats.UniquePhones)
	return stats, err
}

func (s *SQLiteStore) GetRecentWhatsAppMessages(limit int) ([]WhatsAppMessage, error) {
	rows, err := s.db.Query(
		`SELECT id, phone, template_name, status, COALESCE(message_id, ''),
		        strftime('%Y-%m-%dT%H:%M:%SZ', sent_at)
		   FROM whatsapp_messages ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []WhatsAppMessage
	for rows.Next() {
		var m WhatsAppMessage
		var sentAt string
		if err := rows.Scan(&m.ID, &m.Phone, &m.TemplateName, &m.Status, &m.MessageID, &sentAt); err != nil {
			return nil, err
		}
		m.SentAt, _ = time.Parse(time.RFC3339, sentAt)
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (s *SQLiteStore) GetCustomerStatusCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM customer_status GROUP BY status`)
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

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

func nullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

func isSQLiteUniqueConstraint(err error) bool {
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}
