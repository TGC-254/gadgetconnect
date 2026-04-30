package zoho

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"time"
)

// Product represents a Zoho Books item with stock information.
type Product struct {
	ID         string
	Name       string
	SKU        string
	Status     string
	Rate       float64
	QtyInStock int
}

type itemListResponse struct {
	Items []struct {
		ItemID      string  `json:"item_id"`
		Name        string  `json:"name"`
		SKU         string  `json:"sku"`
		Rate        float64 `json:"rate"`
		StockOnHand float64 `json:"stock_on_hand"`
		Status      string  `json:"status"`
	} `json:"items"`
	PageContext struct {
		Page        int  `json:"page"`
		PerPage     int  `json:"per_page"`
		HasMorePage bool `json:"has_more_page"`
	} `json:"page_context"`
}

// FetchProducts fetches all active items from Zoho Books with stock levels.
func (c *Client) FetchProducts() ([]Product, error) {
	var all []Product
	page := 1

	for {
		params := url.Values{
			"page":      {fmt.Sprintf("%d", page)},
			"per_page":  {"200"},
			"filter_by": {"Status.Active"},
		}

		body, err := c.Get("/items", params)
		if err != nil {
			if errors.Is(err, ErrDailyRateLimit) {
				return nil, fmt.Errorf("fetching items page %d: %w", page, err)
			}
			log.Printf("Items page %d failed, retrying in 5s: %v", page, err)
			time.Sleep(5 * time.Second)
			body, err = c.Get("/items", params)
			if err != nil {
				log.Printf("Items page %d failed after retry, aborting with %d items collected", page, len(all))
				return all, fmt.Errorf("fetching items page %d: %w", page, err)
			}
		}

		var resp itemListResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return all, fmt.Errorf("parsing items page %d: %w", page, err)
		}

		for _, item := range resp.Items {
			all = append(all, Product{
				ID:         item.ItemID,
				Name:       item.Name,
				SKU:        item.SKU,
				Status:     item.Status,
				Rate:       item.Rate,
				QtyInStock: int(item.StockOnHand),
			})
		}

		if !resp.PageContext.HasMorePage {
			break
		}
		page++
	}

	return all, nil
}
