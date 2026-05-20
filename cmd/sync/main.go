package main

import (
	"log"
	"os"
	"os/signal"
	"strconv"
	gosync "sync"
	"syscall"
	"time"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/state"
	"gadgetconnect/internal/sync"
	"gadgetconnect/internal/zoho"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	cfg := loadConfig()

	store, err := state.NewStore(cfg.databaseURL, cfg.stateDBPath)
	if err != nil {
		log.Fatalf("Failed to open state store: %v", err)
	}
	defer store.Close()

	zohoClient, err := zoho.NewClient(
		cfg.zohoClientID,
		cfg.zohoClientSecret,
		cfg.zohoRefreshToken,
		cfg.zohoOrgID,
		store,
	)
	if err != nil {
		log.Fatalf("Failed to create Zoho client: %v", err)
	}

	attioClient, err := attio.NewClient(cfg.attioAPIKey)
	if err != nil {
		log.Fatalf("Failed to create Attio client: %v", err)
	}

	runner := sync.NewRunner(zohoClient, attioClient, store, cfg.lowStockThreshold, cfg.forceFullSync, cfg.customerLimit)

	// Track active run ID so we can mark it failed on shutdown.
	var activeRunMu gosync.Mutex
	var activeRunID int64

	doSync := func() {
		runID, err := store.StartSyncRun("scheduler")
		if err != nil {
			if err == state.ErrSyncAlreadyRunning {
				log.Println("Sync skipped: another sync is already running")
				return
			}
			log.Printf("Failed to start sync run: %v", err)
			return
		}

		activeRunMu.Lock()
		activeRunID = runID
		activeRunMu.Unlock()

		summary, runErr := runner.Run()
		errText := ""
		if runErr != nil {
			errText = runErr.Error()
			log.Printf("Sync run %d failed: %v", runID, runErr)
		}
		if finishErr := store.FinishSyncRun(runID, errText); finishErr != nil {
			log.Printf("Failed to finish sync run %d: %v", runID, finishErr)
		}
		if summary != nil {
			sd := state.SyncSummaryData{
				RunID:              runID,
				CustomersTotal:     summary.CustomersTotal,
				CustomersUpserted:  summary.CustomersUpserted,
				CustomersUnchanged: summary.CustomersUnchanged,
				CustomerErrors:     summary.CustomerErrors,
				ProductsTotal:      summary.ProductsTotal,
				ProductsUpserted:   summary.ProductsUpserted,
				ProductsUnchanged:  summary.ProductsUnchanged,
				ProductErrors:      summary.ProductErrors,
				StockEvents:        summary.StockEvents,
				ContactsFetched:    summary.ContactsFetched,
				OrdersFetched:      summary.OrdersFetched,
			}
			if saveErr := store.SaveSyncSummary(runID, sd); saveErr != nil {
				log.Printf("Failed to save sync summary %d: %v", runID, saveErr)
			}
		}

		activeRunMu.Lock()
		activeRunID = 0
		activeRunMu.Unlock()
	}

	// Run once immediately.
	doSync()
	if cfg.runOnce {
		log.Println("RUN_ONCE enabled; exiting after initial sync.")
		return
	}

	// Set up ticker for recurring syncs.
	ticker := time.NewTicker(time.Duration(cfg.syncIntervalMin) * time.Minute)
	defer ticker.Stop()

	// Graceful shutdown.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)

	log.Printf("Sync service running (interval: %dm). Ctrl+C to stop.", cfg.syncIntervalMin)

	for {
		select {
		case <-ticker.C:
			doSync()
		case sig := <-quit:
			log.Printf("Received %v, shutting down...", sig)
			activeRunMu.Lock()
			rid := activeRunID
			activeRunMu.Unlock()
			if rid != 0 {
				log.Printf("Marking interrupted sync run %d as failed", rid)
				_ = store.FinishSyncRun(rid, "sync interrupted by shutdown signal")
			}
			return
		}
	}
}

type config struct {
	zohoClientID      string
	zohoClientSecret  string
	zohoRefreshToken  string
	zohoOrgID         string
	attioAPIKey       string
	lowStockThreshold int
	forceFullSync     bool
	runOnce           bool
	syncIntervalMin   int
	databaseURL       string
	stateDBPath       string
	customerLimit     int
}

func loadConfig() config {
	cfg := config{
		zohoClientID:      requireEnv("ZOHO_CLIENT_ID"),
		zohoClientSecret:  requireEnv("ZOHO_CLIENT_SECRET"),
		zohoRefreshToken:  requireEnv("ZOHO_REFRESH_TOKEN"),
		zohoOrgID:         os.Getenv("ZOHO_ORG_ID"),
		attioAPIKey:       requireEnv("ATTIO_API_KEY"),
		lowStockThreshold: envInt("LOW_STOCK_THRESHOLD", 10),
		forceFullSync:     envBool("FORCE_FULL_SYNC", false),
		runOnce:           envBool("RUN_ONCE", false),
		syncIntervalMin:   envInt("SYNC_INTERVAL_MINUTES", 180),
		databaseURL:       os.Getenv("DATABASE_URL"),
		stateDBPath:       envDefault("STATE_DB_PATH", "./sync_state.db"),
		customerLimit:     envInt("SYNC_LIMIT", 0),
	}
	return cfg
}

func requireEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("Required environment variable %s is not set", key)
	}
	return val
}

func envDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func envInt(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	n, err := strconv.Atoi(val)
	if err != nil {
		log.Fatalf("Invalid integer for %s: %v", key, err)
	}
	return n
}

func envBool(key string, fallback bool) bool {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	b, err := strconv.ParseBool(val)
	if err != nil {
		log.Fatalf("Invalid boolean for %s: %v", key, err)
	}
	return b
}
