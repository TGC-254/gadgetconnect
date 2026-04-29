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
