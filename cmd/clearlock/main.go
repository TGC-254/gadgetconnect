// clearlock resets any stuck "running" sync_runs rows left by an interrupted sync.
//
// Usage:
//
//	source .env.local && go run ./cmd/clearlock
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
)

func main() {
	dbURL := os.Getenv("DATABASE_URL")
	dbPath := os.Getenv("STATE_DB_PATH")
	if dbPath == "" {
		dbPath = "./sync_state.db"
	}

	var db *sql.DB
	var err error
	if dbURL != "" {
		db, err = sql.Open("postgres", dbURL)
		fmt.Println("Using Postgres")
	} else {
		db, err = sql.Open("sqlite3", dbPath)
		fmt.Println("Using SQLite:", dbPath)
	}
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	var query string
	if dbURL != "" {
		query = `UPDATE sync_runs SET status = 'failed', finished_at = $1, error = 'cleared by clearlock after interrupted run' WHERE status = 'running'`
	} else {
		query = `UPDATE sync_runs SET status = 'failed', finished_at = ?, error = 'cleared by clearlock after interrupted run' WHERE status = 'running'`
	}

	res, err := db.Exec(query, time.Now())
	if err != nil {
		log.Fatalf("update: %v", err)
	}
	n, _ := res.RowsAffected()
	fmt.Printf("Cleared %d stuck sync lock(s)\n", n)
}
