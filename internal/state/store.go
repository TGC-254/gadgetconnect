package state

import (
	"database/sql"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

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
	GetCustomerStatus(customerID string) (string, error)
	SetCustomerStatus(customerID string, status string) error
	Close() error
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

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}
