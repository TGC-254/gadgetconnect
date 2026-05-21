package attio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gadgetconnect/internal/customers"
)

type CRMClient interface {
	FindCustomerByPhone(ctx context.Context, phone string) (*Customer, error)
	AddNote(ctx context.Context, recordID string, note string) error
	CreateTask(ctx context.Context, task Task) error
	UpdateCustomerWhatsAppStatus(ctx context.Context, recordID string, status string) error
	UpdateCustomerOptIn(ctx context.Context, recordID string, optedIn bool) error
	UpdatePreferredCategory(ctx context.Context, recordID string, category string) error
}

type Customer struct {
	RecordID             string
	ObjectSlug           string
	Name                 string
	Phone                string
	Segment              string
	OptedInWhatsApp      bool
	LastPurchaseDate     string
	PreferredCategory    string
	LastProductPurchased string
	LastWhatsAppSentAt   time.Time
	AssignedSalesperson  string
}

type Task struct {
	RecordID    string
	ObjectSlug  string
	Title       string
	Body        string
	Priority    string
	WorkflowKey string
	DueAt       time.Time
}

type DeliveryUpdate struct {
	Status       string
	DeliveredAt  time.Time
	ReadAt       time.Time
	FailedReason string
}

type CRMService struct {
	client     *Client
	objectSlug string
}

func NewCRMService(client *Client, objectSlug string) *CRMService {
	objectSlug = strings.TrimSpace(objectSlug)
	if objectSlug == "" {
		objectSlug = "customers"
	}
	return &CRMService{client: client, objectSlug: objectSlug}
}

func (s *CRMService) FindCustomerByPhone(ctx context.Context, phone string) (*Customer, error) {
	if s == nil || s.client == nil {
		return nil, nil
	}
	normalized, err := customers.NormalizePhone(phone)
	if err != nil {
		return nil, nil
	}
	digits := strings.TrimPrefix(normalized, "+")
	candidates := []string{normalized, digits, "whatsapp:" + normalized}
	for _, attr := range []string{"whatsapp_phone", "whatsapp_number", "phone", "mobile"} {
		for _, candidate := range candidates {
			record, findErr := s.client.FindRecordByAttribute(s.objectSlug, attr, candidate)
			if findErr != nil {
				continue
			}
			if record == nil {
				continue
			}
			customer := customerFromRecord(record, s.objectSlug)
			if customer.RecordID == "" {
				continue
			}
			if customer.Phone == "" {
				customer.Phone = normalized
			}
			return customer, nil
		}
	}
	return nil, nil
}

func (s *CRMService) AddNote(ctx context.Context, recordID string, note string) error {
	if s == nil || s.client == nil || strings.TrimSpace(recordID) == "" || strings.TrimSpace(note) == "" {
		return nil
	}
	return s.client.CreateNote(s.objectSlug, recordID, "WhatsApp CRM Automation", note)
}

func (s *CRMService) CreateTask(ctx context.Context, task Task) error {
	if s == nil || s.client == nil || strings.TrimSpace(task.RecordID) == "" {
		return nil
	}
	objectSlug := firstString(task.ObjectSlug, s.objectSlug)
	title := firstString(task.Title, "WhatsApp follow-up")
	var body strings.Builder
	body.WriteString("Task: ")
	body.WriteString(title)
	body.WriteString("\nPriority: ")
	body.WriteString(firstString(task.Priority, "normal"))
	if task.WorkflowKey != "" {
		body.WriteString("\nWorkflow: ")
		body.WriteString(task.WorkflowKey)
	}
	if !task.DueAt.IsZero() {
		body.WriteString("\nDue: ")
		body.WriteString(task.DueAt.Format(time.RFC3339))
	}
	if strings.TrimSpace(task.Body) != "" {
		body.WriteString("\n\n")
		body.WriteString(strings.TrimSpace(task.Body))
	}

	// TODO: Replace this note-backed task stub with Attio's task/list API once
	// the client's workspace task object and field IDs are confirmed.
	return s.client.CreateNote(objectSlug, task.RecordID, "WhatsApp Task: "+title, body.String())
}

func (s *CRMService) UpdateCustomerWhatsAppStatus(ctx context.Context, recordID string, status string) error {
	status = strings.TrimSpace(status)
	return s.updateCustomerWithFallbacks(recordID,
		map[string]interface{}{"whatsapp_status": status},
		map[string]interface{}{"last_whatsapp_status": status},
	)
}

func (s *CRMService) UpdateCustomerOptIn(ctx context.Context, recordID string, optedIn bool) error {
	selectValue := "No"
	if optedIn {
		selectValue = "Yes"
	}
	return s.updateCustomerWithFallbacks(recordID,
		map[string]interface{}{"opted_in_whatsapp": optedIn},
		map[string]interface{}{"whatsapp_opt_in": selectValue},
	)
}

func (s *CRMService) UpdatePreferredCategory(ctx context.Context, recordID string, category string) error {
	category = strings.TrimSpace(category)
	if category == "" {
		return nil
	}
	return s.updateCustomerWithFallbacks(recordID,
		map[string]interface{}{"preferred_category": category},
		map[string]interface{}{"product_interest": category},
	)
}

func (s *CRMService) UpdateLastWhatsAppSent(ctx context.Context, recordID string, sentAt time.Time) error {
	if sentAt.IsZero() {
		sentAt = time.Now().UTC()
	}
	return s.updateCustomer(recordID, map[string]interface{}{
		"last_whatsapp_sent_at": sentAt.Format(time.RFC3339),
	})
}

func (s *CRMService) UpdateLastWhatsAppReply(ctx context.Context, recordID string, repliedAt time.Time) error {
	if repliedAt.IsZero() {
		repliedAt = time.Now().UTC()
	}
	return s.updateCustomer(recordID, map[string]interface{}{
		"last_whatsapp_reply_at": repliedAt.Format(time.RFC3339),
	})
}

func (s *CRMService) UpdateWhatsAppDelivery(ctx context.Context, recordID string, update DeliveryUpdate) error {
	values := map[string]interface{}{}
	if update.Status != "" {
		values["whatsapp_status"] = update.Status
	}
	if !update.DeliveredAt.IsZero() {
		values["last_whatsapp_delivered_at"] = update.DeliveredAt.Format(time.RFC3339)
	}
	if !update.ReadAt.IsZero() {
		values["last_whatsapp_read_at"] = update.ReadAt.Format(time.RFC3339)
	}
	if update.FailedReason != "" {
		values["last_whatsapp_failed_reason"] = update.FailedReason
	}
	return s.updateCustomer(recordID, values)
}

func (s *CRMService) updateCustomer(recordID string, values map[string]interface{}) error {
	if s == nil || s.client == nil || strings.TrimSpace(recordID) == "" || len(values) == 0 {
		return nil
	}
	return s.client.UpdateRecord(s.objectSlug, recordID, values)
}

func (s *CRMService) updateCustomerWithFallbacks(recordID string, candidates ...map[string]interface{}) error {
	var lastErr error
	for _, values := range candidates {
		if len(values) == 0 {
			continue
		}
		err := s.updateCustomer(recordID, values)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func customerFromRecord(record map[string]interface{}, objectSlug string) *Customer {
	customer := &Customer{
		RecordID:             recordIDFromMap(record),
		ObjectSlug:           objectSlug,
		Name:                 lookupString(record, "name", "full_name", "customer_name"),
		Phone:                lookupString(record, "whatsapp_phone", "whatsapp_number", "phone", "mobile"),
		Segment:              lookupString(record, "segment", "customer_segment"),
		OptedInWhatsApp:      lookupBool(record, "opted_in_whatsapp", "whatsapp_opt_in"),
		LastPurchaseDate:     lookupString(record, "last_purchase_date"),
		PreferredCategory:    lookupString(record, "preferred_category"),
		LastProductPurchased: lookupString(record, "last_product_purchased", "last_product_bought"),
		AssignedSalesperson:  lookupString(record, "assigned_salesperson"),
	}
	customer.LastWhatsAppSentAt = lookupTime(record, "last_whatsapp_sent_at")
	return customer
}

func recordIDFromMap(record map[string]interface{}) string {
	id, ok := record["id"].(map[string]interface{})
	if !ok {
		return lookupString(record, "record_id")
	}
	return valueToString(id["record_id"])
}

func lookupString(payload interface{}, keys ...string) string {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[normalizeKey(key)] = struct{}{}
	}
	if value, ok := findValue(payload, keySet); ok {
		return valueToString(value)
	}
	return ""
}

func lookupBool(payload interface{}, keys ...string) bool {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[normalizeKey(key)] = struct{}{}
	}
	value, ok := findValue(payload, keySet)
	if !ok {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "yes", "y", "1":
			return true
		default:
			return false
		}
	default:
		return strings.EqualFold(valueToString(value), "true")
	}
}

func lookupTime(payload interface{}, keys ...string) time.Time {
	value := lookupString(payload, keys...)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t
		}
	}
	return time.Time{}
}

func findValue(value interface{}, keys map[string]struct{}) (interface{}, bool) {
	switch v := value.(type) {
	case map[string]interface{}:
		if values, ok := v["values"].(map[string]interface{}); ok {
			if found, ok := findValue(values, keys); ok {
				return found, true
			}
		}
		for key, item := range v {
			if _, ok := keys[normalizeKey(key)]; ok {
				return item, true
			}
		}
		for _, item := range v {
			if found, ok := findValue(item, keys); ok {
				return found, true
			}
		}
	case []interface{}:
		for _, item := range v {
			if found, ok := findValue(item, keys); ok {
				return found, true
			}
		}
	}
	return nil, false
}

func valueToString(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case float64, bool:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	case map[string]interface{}:
		for _, key := range []string{"value", "text", "phone_number", "original_phone_number", "email_address", "full_name", "name", "title"} {
			if str := valueToString(v[key]); str != "" {
				return str
			}
		}
	case []interface{}:
		for _, item := range v {
			if str := valueToString(item); str != "" {
				return str
			}
		}
	}
	return ""
}

func normalizeKey(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func firstString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
