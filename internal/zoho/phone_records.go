package zoho

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"time"
)

// PhoneRecord is phone evidence from a Zoho document that is not otherwise
// used as a purchase signal.
type PhoneRecord struct {
	CustomerID string
	Phone      string
	CreatedAt  time.Time
}

type addressRaw struct {
	Phone string `json:"phone"`
}

type contactPersonRaw struct {
	Email              string `json:"email"`
	ContactPersonEmail string `json:"contact_person_email"`
	Phone              string `json:"phone"`
	Mobile             string `json:"mobile"`
}

func (p contactPersonRaw) email() string {
	return firstNonEmpty(p.Email, p.ContactPersonEmail)
}

type salesOrderPhoneListResponse struct {
	SalesOrders []salesOrderPhoneRaw `json:"salesorders"`
	PageContext struct {
		Page        int  `json:"page"`
		PerPage     int  `json:"per_page"`
		HasMorePage bool `json:"has_more_page"`
	} `json:"page_context"`
}

type salesOrderPhoneRaw struct {
	SalesOrderID             string             `json:"salesorder_id"`
	CustomerID               string             `json:"customer_id"`
	Phone                    string             `json:"phone"`
	BillingAddress           addressRaw         `json:"billing_address"`
	ShippingAddress          addressRaw         `json:"shipping_address"`
	ContactPersonsAssociated []contactPersonRaw `json:"contact_persons_associated"`
	Date                     string             `json:"date"`
	CreatedTime              string             `json:"created_time"`
}

type deliveryChallanPhoneListResponse struct {
	DeliveryChallans []deliveryChallanPhoneRaw `json:"deliverychallans"`
	PageContext      struct {
		Page        int  `json:"page"`
		PerPage     int  `json:"per_page"`
		HasMorePage bool `json:"has_more_page"`
	} `json:"page_context"`
}

type deliveryChallanPhoneRaw struct {
	DeliveryChallanID string     `json:"deliverychallan_id"`
	CustomerID        string     `json:"customer_id"`
	Phone             string     `json:"phone"`
	ShippingAddress   addressRaw `json:"shipping_address"`
	Date              string     `json:"date"`
	CreatedTime       string     `json:"created_time"`
}

// FetchSalesOrderPhoneRecords fetches phone numbers from Zoho sales orders.
// These records are used only to fill the existing customer phone field.
func (c *Client) FetchSalesOrderPhoneRecords() ([]PhoneRecord, error) {
	var records []PhoneRecord
	page := 1

	for {
		params := url.Values{
			"page":        {fmt.Sprintf("%d", page)},
			"per_page":    {"200"},
			"filter_by":   {"Status.All"},
			"sort_column": {"date"},
			"sort_order":  {"D"},
		}

		body, err := c.Get("/salesorders", params)
		if err != nil {
			if errors.Is(err, ErrDailyRateLimit) {
				return nil, fmt.Errorf("fetching sales order phones page %d: %w", page, err)
			}
			log.Printf("Sales order phone page %d failed, retrying in 5s: %v", page, err)
			time.Sleep(5 * time.Second)
			body, err = c.Get("/salesorders", params)
			if err != nil {
				log.Printf("Sales order phone page %d failed after retry, aborting with %d phone records collected", page, len(records))
				return records, fmt.Errorf("fetching sales order phones page %d: %w", page, err)
			}
		}

		var resp salesOrderPhoneListResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return records, fmt.Errorf("parsing sales order phones page %d: %w", page, err)
		}

		for _, so := range resp.SalesOrders {
			records = append(records, PhoneRecord{
				CustomerID: so.CustomerID,
				Phone:      salesOrderPhone(so),
				CreatedAt:  parseZohoRecordTime(so.CreatedTime, so.Date),
			})
		}

		log.Printf("Fetched sales order phone page %d (%d phone records total)", page, len(records))
		if !resp.PageContext.HasMorePage {
			break
		}
		page++
	}

	return records, nil
}

// FetchDeliveryPhoneRecords fetches phone numbers from Zoho delivery challans.
// These records are used only to fill the existing customer phone field.
func (c *Client) FetchDeliveryPhoneRecords() ([]PhoneRecord, error) {
	var records []PhoneRecord
	page := 1

	for {
		params := url.Values{
			"page":        {fmt.Sprintf("%d", page)},
			"per_page":    {"200"},
			"filter_by":   {"Status.All"},
			"sort_column": {"date"},
			"sort_order":  {"D"},
		}

		body, err := c.Get("/deliverychallans", params)
		if err != nil {
			if errors.Is(err, ErrDailyRateLimit) {
				return nil, fmt.Errorf("fetching delivery phones page %d: %w", page, err)
			}
			log.Printf("Delivery phone page %d failed, retrying in 5s: %v", page, err)
			time.Sleep(5 * time.Second)
			body, err = c.Get("/deliverychallans", params)
			if err != nil {
				log.Printf("Delivery phone page %d failed after retry, aborting with %d phone records collected", page, len(records))
				return records, fmt.Errorf("fetching delivery phones page %d: %w", page, err)
			}
		}

		var resp deliveryChallanPhoneListResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return records, fmt.Errorf("parsing delivery phones page %d: %w", page, err)
		}

		for _, dc := range resp.DeliveryChallans {
			records = append(records, PhoneRecord{
				CustomerID: dc.CustomerID,
				Phone:      firstNonEmpty(dc.Phone, dc.ShippingAddress.Phone),
				CreatedAt:  parseZohoRecordTime(dc.CreatedTime, dc.Date),
			})
		}

		log.Printf("Fetched delivery phone page %d (%d phone records total)", page, len(records))
		if !resp.PageContext.HasMorePage {
			break
		}
		page++
	}

	return records, nil
}

func salesOrderPhone(so salesOrderPhoneRaw) string {
	phone := firstNonEmpty(so.Phone, so.BillingAddress.Phone, so.ShippingAddress.Phone)
	for _, person := range so.ContactPersonsAssociated {
		if phone == "" {
			phone = firstNonEmpty(person.Mobile, person.Phone)
		}
		if phone != "" {
			break
		}
	}
	return phone
}

func parseZohoRecordTime(createdTime, date string) time.Time {
	if createdTime != "" {
		if t, err := time.Parse("2006-01-02T15:04:05-0700", createdTime); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, createdTime); err == nil {
			return t
		}
	}
	if date != "" {
		if t, err := time.Parse("2006-01-02", date); err == nil {
			return t
		}
	}
	return time.Time{}
}
