package zoho

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"time"
)

type SalesOrder struct {
	ID            string
	ContactID     string
	ContactName   string
	CustomerEmail string
	CustomerPhone string
	GrandTotal    float64
	CreatedTime   time.Time
	LineItems     []LineItem
}

type LineItem struct {
	ProductID   string
	ProductName string
	Quantity    float64
	TotalPrice  float64
}

type invoiceListResponse struct {
	Invoices    []invoiceRaw `json:"invoices"`
	PageContext struct {
		Page        int  `json:"page"`
		PerPage     int  `json:"per_page"`
		HasMorePage bool `json:"has_more_page"`
	} `json:"page_context"`
}

type invoiceRaw struct {
	InvoiceID                string             `json:"invoice_id"`
	CustomerID               string             `json:"customer_id"`
	CustomerName             string             `json:"customer_name"`
	Email                    string             `json:"email"`
	Phone                    string             `json:"phone"`
	BillingAddress           addressRaw         `json:"billing_address"`
	ShippingAddress          addressRaw         `json:"shipping_address"`
	Date                     string             `json:"date"`
	Total                    float64            `json:"total"`
	Status                   string             `json:"status"`
	LineItems                []lineItemRaw      `json:"line_items"`
	ContactPersonsAssociated []contactPersonRaw `json:"contact_persons_associated"`
	// The list endpoint includes item_name for single-item invoices.
	ItemName string `json:"item_name"`
}

type lineItemRaw struct {
	ItemID    string  `json:"item_id"`
	Name      string  `json:"name"`
	Quantity  float64 `json:"quantity"`
	ItemTotal float64 `json:"item_total"`
}

type invoiceDetailResponse struct {
	Invoice struct {
		LineItems []lineItemRaw `json:"line_items"`
	} `json:"invoice"`
}

// FetchSalesOrders fetches all paid invoices from Zoho Books.
// Uses ONLY the list endpoint (fast). Line item details are fetched
// separately via FetchInvoiceLineItems for specific invoices.
func (c *Client) FetchSalesOrders() ([]SalesOrder, error) {
	return c.fetchSalesOrders(url.Values{
		"status":      {"paid"},
		"sort_column": {"date"},
		"sort_order":  {"D"},
	}, "invoices")
}

// FetchSalesOrdersForCustomer fetches paid invoices for a single Zoho customer.
func (c *Client) FetchSalesOrdersForCustomer(customerID string) ([]SalesOrder, error) {
	if customerID == "" {
		return nil, nil
	}
	return c.fetchSalesOrders(url.Values{
		"customer_id": {customerID},
		"status":      {"paid"},
		"sort_column": {"date"},
		"sort_order":  {"D"},
	}, "customer invoices")
}

func (c *Client) fetchSalesOrders(baseParams url.Values, label string) ([]SalesOrder, error) {
	var allRaw []invoiceRaw
	page := 1
	var fetchErr error

	for {
		params := cloneValues(baseParams)
		params.Set("page", fmt.Sprintf("%d", page))
		params.Set("per_page", "200")

		body, err := c.Get("/invoices", params)
		if err != nil {
			if errors.Is(err, ErrDailyRateLimit) {
				return nil, fmt.Errorf("fetching invoices page %d: %w", page, err)
			}
			log.Printf("Invoice page %d failed, retrying in 5s: %v", page, err)
			time.Sleep(5 * time.Second)
			body, err = c.Get("/invoices", params)
			if err != nil {
				fetchErr = fmt.Errorf("fetching invoices page %d: %w", page, err)
				log.Printf("Invoice page %d failed after retry, aborting with %d invoices collected", page, len(allRaw))
				break
			}
		}

		var resp invoiceListResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			fetchErr = fmt.Errorf("parsing invoices page %d: %w", page, err)
			break
		}

		allRaw = append(allRaw, resp.Invoices...)
		log.Printf("Fetched %s page %d (%d invoices total)", label, page, len(allRaw))

		if !resp.PageContext.HasMorePage {
			break
		}
		page++
	}

	if len(allRaw) == 0 {
		return nil, fetchErr
	}

	// Build orders from list data. The list is sorted newest first by Zoho.
	var orders []SalesOrder

	for _, inv := range allRaw {
		email, phone := invoiceContactDetails(inv)
		so := SalesOrder{
			ID:            inv.InvoiceID,
			ContactID:     inv.CustomerID,
			ContactName:   inv.CustomerName,
			CustomerEmail: email,
			CustomerPhone: phone,
			GrandTotal:    inv.Total,
		}
		if t, err := time.Parse("2006-01-02", inv.Date); err == nil {
			so.CreatedTime = t
		}

		if len(inv.LineItems) > 0 {
			so.LineItems = convertLineItems(inv.LineItems)
		}

		// Use item_name from the list response if available (covers single-item invoices
		// on Zoho responses that omit line item IDs).
		if len(so.LineItems) == 0 && inv.ItemName != "" {
			so.LineItems = []LineItem{{ProductName: inv.ItemName}}
		}
		orders = append(orders, so)
	}

	return orders, fetchErr
}

func cloneValues(values url.Values) url.Values {
	cloned := make(url.Values, len(values))
	for key, vals := range values {
		cloned[key] = append([]string(nil), vals...)
	}
	return cloned
}

func convertLineItems(raw []lineItemRaw) []LineItem {
	items := make([]LineItem, 0, len(raw))
	for _, li := range raw {
		items = append(items, LineItem{
			ProductID:   li.ItemID,
			ProductName: li.Name,
			Quantity:    li.Quantity,
			TotalPrice:  li.ItemTotal,
		})
	}
	return items
}

func invoiceContactDetails(inv invoiceRaw) (email string, phone string) {
	email = inv.Email
	phone = firstNonEmpty(inv.Phone, inv.BillingAddress.Phone, inv.ShippingAddress.Phone)
	for _, person := range inv.ContactPersonsAssociated {
		if email == "" {
			email = person.email()
		}
		if phone == "" {
			phone = person.Mobile
		}
		if phone == "" {
			phone = person.Phone
		}
		if email != "" && phone != "" {
			break
		}
	}
	return email, phone
}

// FetchInvoiceLineItems fetches line items for a specific invoice.
// Used for targeted lookups, not bulk fetching.
func (c *Client) FetchInvoiceLineItems(invoiceID string) ([]LineItem, error) {
	body, err := c.Get("/invoices/"+invoiceID, nil)
	if err != nil {
		return nil, err
	}

	var detail invoiceDetailResponse
	if err := json.Unmarshal(body, &detail); err != nil {
		return nil, err
	}

	var items []LineItem
	return append(items, convertLineItems(detail.Invoice.LineItems)...), nil
}
