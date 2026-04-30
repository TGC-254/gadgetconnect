package zoho

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"time"
)

// Contact represents a Zoho Books contact with phone info.
type Contact struct {
	ID    string
	Name  string
	Phone string
	Email string
}

type contactListResponse struct {
	Contacts []struct {
		ContactID      string `json:"contact_id"`
		ContactName    string `json:"contact_name"`
		Phone          string `json:"phone"`
		Mobile         string `json:"mobile"`
		Email          string `json:"email"`
		Status         string `json:"status"`
		ContactPersons []struct {
			Email  string `json:"email"`
			Phone  string `json:"phone"`
			Mobile string `json:"mobile"`
		} `json:"contact_persons"`
	} `json:"contacts"`
	PageContext struct {
		Page        int  `json:"page"`
		PerPage     int  `json:"per_page"`
		HasMorePage bool `json:"has_more_page"`
	} `json:"page_context"`
}

// FetchContacts fetches all active contacts from Zoho Books.
func (c *Client) FetchContacts() ([]Contact, error) {
	var all []Contact
	page := 1

	for {
		params := url.Values{
			"page":     {fmt.Sprintf("%d", page)},
			"per_page": {"200"},
			"status":   {"active"},
		}

		body, err := c.Get("/contacts", params)
		if err != nil {
			if errors.Is(err, ErrDailyRateLimit) {
				return nil, fmt.Errorf("fetching contacts page %d: %w", page, err)
			}
			log.Printf("Contacts page %d failed, retrying in 5s: %v", page, err)
			time.Sleep(5 * time.Second)
			body, err = c.Get("/contacts", params)
			if err != nil {
				log.Printf("Contacts page %d failed after retry, aborting with %d contacts collected", page, len(all))
				return all, fmt.Errorf("fetching contacts page %d: %w", page, err)
			}
		}

		var resp contactListResponse
		if err := json.Unmarshal(body, &resp); err != nil {
			return all, fmt.Errorf("parsing contacts page %d: %w", page, err)
		}

		for _, ct := range resp.Contacts {
			email := ct.Email
			phone := firstNonEmpty(ct.Mobile, ct.Phone)
			for _, person := range ct.ContactPersons {
				if email == "" {
					email = person.Email
				}
				if phone == "" {
					phone = firstNonEmpty(person.Mobile, person.Phone)
				}
				if email != "" && phone != "" {
					break
				}
			}
			all = append(all, Contact{
				ID:    ct.ContactID,
				Name:  ct.ContactName,
				Phone: phone,
				Email: email,
			})
		}

		log.Printf("Fetched contacts page %d (%d contacts total)", page, len(all))

		if !resp.PageContext.HasMorePage {
			break
		}
		page++
	}

	return all, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
