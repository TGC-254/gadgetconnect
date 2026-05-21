package workflows

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/audit"
	"gadgetconnect/internal/idempotency"
	"gadgetconnect/internal/whatsapp"
)

type fakeSender struct {
	messages []whatsapp.WhatsAppMessage
	err      error
}

func (s *fakeSender) SendWhatsApp(ctx context.Context, msg whatsapp.WhatsAppMessage) (*whatsapp.SendResult, error) {
	s.messages = append(s.messages, msg)
	if s.err != nil {
		return nil, s.err
	}
	return &whatsapp.SendResult{Provider: "twilio", MessageSID: "SM123", Status: "queued", To: "whatsapp:" + msg.To}, nil
}

type fakeCRM struct {
	customer          *attio.Customer
	notes             []string
	tasks             []attio.Task
	statuses          []string
	optedInUpdates    []bool
	preferredCategory string
}

func (c *fakeCRM) FindCustomerByPhone(ctx context.Context, phone string) (*attio.Customer, error) {
	return c.customer, nil
}

func (c *fakeCRM) AddNote(ctx context.Context, recordID string, note string) error {
	c.notes = append(c.notes, note)
	return nil
}

func (c *fakeCRM) CreateTask(ctx context.Context, task attio.Task) error {
	c.tasks = append(c.tasks, task)
	return nil
}

func (c *fakeCRM) UpdateCustomerWhatsAppStatus(ctx context.Context, recordID string, status string) error {
	c.statuses = append(c.statuses, status)
	return nil
}

func (c *fakeCRM) UpdateCustomerOptIn(ctx context.Context, recordID string, optedIn bool) error {
	c.optedInUpdates = append(c.optedInUpdates, optedIn)
	return nil
}

func (c *fakeCRM) UpdatePreferredCategory(ctx context.Context, recordID string, category string) error {
	c.preferredCategory = category
	return nil
}

func TestHandleSegmentChangedSendsRiskyMessage(t *testing.T) {
	sender := &fakeSender{}
	crm := &fakeCRM{}
	engine := NewEngine(sender, crm, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{
		AppBaseURL: "https://example.com",
	}, nil)

	result, err := engine.HandleSegmentChanged(context.Background(), SegmentChangedEvent{
		EventType:  "record.updated",
		RecordID:   "rec_123",
		OldSegment: "Active",
		NewSegment: "Risky",
		Customer: attio.Customer{
			RecordID:        "rec_123",
			Name:            "Brian",
			Phone:           "0712345678",
			OptedInWhatsApp: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "sent" || result.WorkflowKey != WorkflowRiskCustomerRecovery {
		t.Fatalf("result = %+v", result)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sender.messages))
	}
	if sender.messages[0].To != "+254712345678" {
		t.Fatalf("To = %q", sender.messages[0].To)
	}
	if !strings.Contains(sender.messages[0].Body, "checking in from Gadget Connect") {
		t.Fatalf("Body = %q", sender.messages[0].Body)
	}
}

func TestHandleSegmentChangedUsesConfiguredTwilioContentTemplate(t *testing.T) {
	sender := &fakeSender{}
	engine := NewEngine(sender, nil, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{
		AppBaseURL: "https://example.com",
		TwilioContentSIDs: map[string]string{
			WorkflowRiskCustomerRecovery: "HXb5b62575e6e4ff6129ad7c8efe1f983e",
		},
	}, nil)

	result, err := engine.HandleSegmentChanged(context.Background(), SegmentChangedEvent{
		EventType:  "record.updated",
		RecordID:   "rec_123",
		OldSegment: "Active",
		NewSegment: "Risky",
		Customer: attio.Customer{
			RecordID:        "rec_123",
			Name:            "Brian",
			Phone:           "0712345678",
			OptedInWhatsApp: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "sent" {
		t.Fatalf("result = %+v", result)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sender.messages))
	}
	if sender.messages[0].TemplateID != "HXb5b62575e6e4ff6129ad7c8efe1f983e" {
		t.Fatalf("TemplateID = %q", sender.messages[0].TemplateID)
	}
	if sender.messages[0].Variables["1"] != "Brian" {
		t.Fatalf("Variables = %+v", sender.messages[0].Variables)
	}
	if sender.messages[0].Variables["2"] != "accessories" {
		t.Fatalf("Variables = %+v", sender.messages[0].Variables)
	}
}

func TestHandleSegmentChangedAddsProductLinkVariables(t *testing.T) {
	sender := &fakeSender{}
	engine := NewEngine(sender, nil, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{
		TwilioContentSIDs: map[string]string{
			WorkflowActiveCustomerUpsell: "HXactive",
		},
	}, nil)

	_, err := engine.HandleSegmentChanged(context.Background(), SegmentChangedEvent{
		EventType:  "record.updated",
		RecordID:   "rec_123",
		OldSegment: "Risky",
		NewSegment: "Active",
		Customer: attio.Customer{
			RecordID:             "rec_123",
			Name:                 "Brian",
			Phone:                "0712345678",
			OptedInWhatsApp:      true,
			LastProductPurchased: "iPhone 13",
			PreferredCategory:    "screen protector",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sender.messages))
	}
	if sender.messages[0].Variables["2"] != "iPhone 13" {
		t.Fatalf("Variables = %+v", sender.messages[0].Variables)
	}
	if sender.messages[0].Variables["3"] != "screen+protector" {
		t.Fatalf("Variables = %+v", sender.messages[0].Variables)
	}
}

func TestHandleSegmentChangedAddsWelcomeLinkVariable(t *testing.T) {
	sender := &fakeSender{}
	engine := NewEngine(sender, nil, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{
		TwilioContentSIDs: map[string]string{
			workflowNewCustomerWelcome: "HXnew",
		},
	}, nil)

	_, err := engine.HandleSegmentChanged(context.Background(), SegmentChangedEvent{
		EventType:  "record.updated",
		RecordID:   "rec_123",
		OldSegment: "Prospect",
		NewSegment: "New",
		Customer: attio.Customer{
			RecordID:        "rec_123",
			Name:            "Brian",
			Phone:           "0712345678",
			OptedInWhatsApp: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sender.messages))
	}
	if sender.messages[0].Variables["1"] != "Brian" || sender.messages[0].Variables["2"] != "accessories" {
		t.Fatalf("Variables = %+v", sender.messages[0].Variables)
	}
}

func TestHandleSegmentChangedSkipsIneligibleEvents(t *testing.T) {
	tests := []SegmentChangedEvent{
		{OldSegment: "Risky", NewSegment: "Risky", Customer: attio.Customer{OptedInWhatsApp: true, Phone: "0712345678"}},
		{OldSegment: "Active", NewSegment: "Unsupported", Customer: attio.Customer{OptedInWhatsApp: true, Phone: "0712345678"}},
		{OldSegment: "Active", NewSegment: "Risky", Customer: attio.Customer{OptedInWhatsApp: false, Phone: "0712345678"}},
		{OldSegment: "Active", NewSegment: "Risky", Customer: attio.Customer{OptedInWhatsApp: true, Phone: "bad"}},
	}
	for _, event := range tests {
		sender := &fakeSender{}
		engine := NewEngine(sender, nil, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{}, nil)
		result, err := engine.HandleSegmentChanged(context.Background(), event)
		if err != nil {
			t.Fatal(err)
		}
		if !result.Skipped {
			t.Fatalf("event %+v was not skipped: %+v", event, result)
		}
		if len(sender.messages) != 0 {
			t.Fatalf("sent messages = %d, want 0", len(sender.messages))
		}
	}
}

func TestHandleSegmentChangedReturnsErrorWhenTwilioFails(t *testing.T) {
	sender := &fakeSender{err: errors.New("twilio down")}
	engine := NewEngine(sender, nil, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{}, nil)

	_, err := engine.HandleSegmentChanged(context.Background(), SegmentChangedEvent{
		EventType:  "record.updated",
		RecordID:   "rec_123",
		OldSegment: "Active",
		NewSegment: "Risky",
		Customer: attio.Customer{
			Name:            "Brian",
			Phone:           "0712345678",
			OptedInWhatsApp: true,
		},
	})
	if err == nil {
		t.Fatal("expected Twilio error")
	}
}

func TestHandleInboundReplyProductRequestCreatesTaskAndSendsLink(t *testing.T) {
	sender := &fakeSender{}
	crm := &fakeCRM{customer: &attio.Customer{RecordID: "rec_123", Name: "Brian", Phone: "+254712345678"}}
	engine := NewEngine(sender, crm, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{}, nil)

	result, err := engine.HandleInboundReply(context.Background(), InboundMessage{
		From:       "whatsapp:+254712345678",
		Body:       "I need a charger",
		MessageSID: "SMIN",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Intent != string(IntentProductCategoryRequest) || result.Category != "charger" {
		t.Fatalf("result = %+v", result)
	}
	if crm.preferredCategory != "charger" {
		t.Fatalf("preferred category = %q", crm.preferredCategory)
	}
	if len(crm.notes) != 1 || len(crm.tasks) != 1 {
		t.Fatalf("notes/tasks = %d/%d", len(crm.notes), len(crm.tasks))
	}
	if len(sender.messages) != 1 || !strings.Contains(sender.messages[0].Body, "https://gadgetconnect.co.ke/?s=charger") {
		t.Fatalf("sent messages = %+v", sender.messages)
	}
}

func TestHandleInboundReplyOptOut(t *testing.T) {
	sender := &fakeSender{}
	crm := &fakeCRM{customer: &attio.Customer{RecordID: "rec_123", Name: "Brian", Phone: "+254712345678"}}
	engine := NewEngine(sender, crm, audit.NewMemoryMessageStore(), idempotency.NewMemoryStore(), EngineConfig{}, nil)

	_, err := engine.HandleInboundReply(context.Background(), InboundMessage{
		From:       "whatsapp:+254712345678",
		Body:       "STOP",
		MessageSID: "SMIN",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(crm.optedInUpdates) != 1 || crm.optedInUpdates[0] {
		t.Fatalf("opt-in updates = %+v", crm.optedInUpdates)
	}
	if len(sender.messages) != 1 || !strings.Contains(sender.messages[0].Body, "won't receive WhatsApp updates") {
		t.Fatalf("sent messages = %+v", sender.messages)
	}
}

func TestHandleStatusCallbackUpdatesMessageStatus(t *testing.T) {
	store := audit.NewMemoryMessageStore()
	_, err := store.Record(context.Background(), audit.WhatsAppMessageLog{
		Phone:            "+254712345678",
		Direction:        DirectionOutbound,
		TwilioMessageSID: "SM123",
		Status:           "sent",
	})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(nil, nil, store, idempotency.NewMemoryStore(), EngineConfig{}, nil)

	result, err := engine.HandleStatusCallback(context.Background(), StatusCallback{
		MessageSID:    "SM123",
		MessageStatus: "delivered",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.WorkflowKey != WorkflowDeliveryStatusLogging {
		t.Fatalf("result = %+v", result)
	}
	msg, err := store.FindBySID(context.Background(), "SM123")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Status != "delivered" || msg.DeliveredAt.IsZero() {
		t.Fatalf("message = %+v", msg)
	}
}
