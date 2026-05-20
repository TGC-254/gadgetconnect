package signals

import (
	"fmt"
	"log"

	"gadgetconnect/internal/state"
	"gadgetconnect/internal/zoho"
)

type StockEvent struct {
	ProductID   string
	ProductName string
	EventType   string // "back_in_stock" or "low_stock"
	CurrentQty  int
}

// DetectStockEvents compares current product stock levels against previous
// state in the store and returns events for back-in-stock and low-stock.
func DetectStockEvents(products []zoho.Product, store state.StateStore, lowStockThreshold int) []StockEvent {
	if bulkStore, ok := store.(interface {
		GetProductStocks([]string) (map[string]int, error)
		SetProductStocks(map[string]int) error
	}); ok {
		return detectStockEventsBulk(products, bulkStore, lowStockThreshold)
	}

	var events []StockEvent

	for _, p := range products {
		prevQty, err := store.GetProductStock(p.ID)
		if err != nil {
			log.Printf("WARNING: could not read previous stock for %s: %v", p.ID, err)
			prevQty = -1
		}

		// Back in stock: was 0, now positive.
		if prevQty == 0 && p.QtyInStock > 0 {
			events = append(events, StockEvent{
				ProductID:   p.ID,
				ProductName: p.Name,
				EventType:   "back_in_stock",
				CurrentQty:  p.QtyInStock,
			})
		}

		// Low stock: current below threshold (and we've seen this product before).
		if p.QtyInStock < lowStockThreshold && p.QtyInStock >= 0 {
			events = append(events, StockEvent{
				ProductID:   p.ID,
				ProductName: p.Name,
				EventType:   fmt.Sprintf("low_stock (qty: %d)", p.QtyInStock),
				CurrentQty:  p.QtyInStock,
			})
		}

		// Persist current stock.
		if err := store.SetProductStock(p.ID, p.QtyInStock); err != nil {
			log.Printf("WARNING: could not persist stock for %s: %v", p.ID, err)
		}
	}

	return events
}

func detectStockEventsBulk(products []zoho.Product, store interface {
	GetProductStocks([]string) (map[string]int, error)
	SetProductStocks(map[string]int) error
}, lowStockThreshold int) []StockEvent {
	productIDs := make([]string, 0, len(products))
	currentStocks := make(map[string]int, len(products))
	for _, p := range products {
		if p.ID == "" {
			continue
		}
		productIDs = append(productIDs, p.ID)
		currentStocks[p.ID] = p.QtyInStock
	}

	previousStocks, err := store.GetProductStocks(productIDs)
	if err != nil {
		log.Printf("WARNING: could not bulk read previous stock: %v", err)
		previousStocks = map[string]int{}
	}

	var events []StockEvent
	for _, p := range products {
		prevQty, ok := previousStocks[p.ID]
		if !ok {
			prevQty = -1
		}

		if prevQty == 0 && p.QtyInStock > 0 {
			events = append(events, StockEvent{
				ProductID:   p.ID,
				ProductName: p.Name,
				EventType:   "back_in_stock",
				CurrentQty:  p.QtyInStock,
			})
		}

		if p.QtyInStock < lowStockThreshold && p.QtyInStock >= 0 {
			events = append(events, StockEvent{
				ProductID:   p.ID,
				ProductName: p.Name,
				EventType:   fmt.Sprintf("low_stock (qty: %d)", p.QtyInStock),
				CurrentQty:  p.QtyInStock,
			})
		}
	}

	if err := store.SetProductStocks(currentStocks); err != nil {
		log.Printf("WARNING: could not bulk persist product stock: %v", err)
	}

	return events
}
