package signals

import (
	"testing"

	"gadgetconnect/internal/zoho"
)

type bulkStockStore struct {
	previous map[string]int
	saved    map[string]int
}

func (s *bulkStockStore) GetProductStocks(productIDs []string) (map[string]int, error) {
	return s.previous, nil
}

func (s *bulkStockStore) SetProductStocks(stocks map[string]int) error {
	s.saved = stocks
	return nil
}

func TestDetectStockEventsBulkReadsAndPersistsInBatches(t *testing.T) {
	store := &bulkStockStore{
		previous: map[string]int{
			"prod_back": 0,
			"prod_ok":   8,
		},
	}

	events := detectStockEventsBulk([]zoho.Product{
		{ID: "prod_back", Name: "Back Phone", QtyInStock: 5},
		{ID: "prod_low", Name: "Low Charger", QtyInStock: 2},
		{ID: "prod_ok", Name: "Enough Stock", QtyInStock: 8},
	}, store, 3)

	if len(events) != 2 {
		t.Fatalf("events len = %d, want 2", len(events))
	}
	if events[0].EventType != "back_in_stock" {
		t.Fatalf("first event = %q", events[0].EventType)
	}
	if events[1].EventType != "low_stock (qty: 2)" {
		t.Fatalf("second event = %q", events[1].EventType)
	}
	if got := store.saved["prod_back"]; got != 5 {
		t.Fatalf("saved prod_back stock = %d, want 5", got)
	}
	if got := store.saved["prod_low"]; got != 2 {
		t.Fatalf("saved prod_low stock = %d, want 2", got)
	}
}
