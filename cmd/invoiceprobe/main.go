// invoiceprobe fetches 5 invoices from the Zoho list endpoint and their
// individual detail endpoints, printing raw JSON for both so we can compare
// exactly what fields each one returns (especially line_items).
//
// Usage:
//
//	go run ./cmd/invoiceprobe
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"

	"gadgetconnect/internal/state"
	"gadgetconnect/internal/zoho"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	clientID := requireEnv("ZOHO_CLIENT_ID")
	clientSecret := requireEnv("ZOHO_CLIENT_SECRET")
	refreshToken := requireEnv("ZOHO_REFRESH_TOKEN")
	orgID := os.Getenv("ZOHO_ORG_ID")
	dbURL := os.Getenv("DATABASE_URL")
	dbPath := envDefault("STATE_DB_PATH", "./sync_state.db")

	store, err := state.NewStore(dbURL, dbPath)
	if err != nil {
		log.Fatalf("state store: %v", err)
	}
	defer store.Close()

	client, err := zoho.NewClient(clientID, clientSecret, refreshToken, orgID, store)
	if err != nil {
		log.Fatalf("zoho client: %v", err)
	}

	// ── 1. Fetch first page of invoices (raw JSON) ───────────────────────────
	fmt.Println("═══════════════════════════════════════════════════════")
	fmt.Println("LIST ENDPOINT  GET /invoices?status=paid&per_page=5")
	fmt.Println("═══════════════════════════════════════════════════════")

	listBody, err := client.Get("/invoices", url.Values{
		"status":   {"paid"},
		"per_page": {"5"},
		"page":     {"1"},
	})
	if err != nil {
		log.Fatalf("list fetch: %v", err)
	}

	// Pretty-print the list response.
	var listPretty interface{}
	if err := json.Unmarshal(listBody, &listPretty); err != nil {
		log.Fatalf("parse list response: %v", err)
	}
	listJSON, _ := json.MarshalIndent(listPretty, "", "  ")
	fmt.Println(string(listJSON))

	// ── 2. Extract invoice IDs from the list ────────────────────────────────
	var listMap map[string]interface{}
	_ = json.Unmarshal(listBody, &listMap)

	invoices, _ := listMap["invoices"].([]interface{})
	if len(invoices) == 0 {
		log.Fatal("no invoices returned from list endpoint")
	}

	// Take up to 2 invoice IDs for the detail probe.
	probeCount := 2
	if len(invoices) < probeCount {
		probeCount = len(invoices)
	}

	for i := 0; i < probeCount; i++ {
		inv, _ := invoices[i].(map[string]interface{})
		invoiceID, _ := inv["invoice_id"].(string)
		if invoiceID == "" {
			continue
		}

		fmt.Printf("\n═══════════════════════════════════════════════════════\n")
		fmt.Printf("DETAIL ENDPOINT  GET /invoices/%s\n", invoiceID)
		fmt.Printf("═══════════════════════════════════════════════════════\n")

		detailBody, err := client.Get("/invoices/"+invoiceID, nil)
		if err != nil {
			log.Printf("detail fetch for %s: %v", invoiceID, err)
			continue
		}

		var detailPretty interface{}
		if err := json.Unmarshal(detailBody, &detailPretty); err != nil {
			log.Printf("parse detail response for %s: %v", invoiceID, err)
			continue
		}
		detailJSON, _ := json.MarshalIndent(detailPretty, "", "  ")
		fmt.Println(string(detailJSON))
	}
}

func requireEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("Required env var %s is not set", key)
	}
	return val
}

func envDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
