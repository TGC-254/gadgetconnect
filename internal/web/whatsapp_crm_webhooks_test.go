package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/audit"
	"gadgetconnect/internal/idempotency"
	"gadgetconnect/internal/whatsapp"
	"gadgetconnect/internal/workflows"

	"github.com/gin-gonic/gin"
)

type webFakeSender struct {
	messages []whatsapp.WhatsAppMessage
}

func (s *webFakeSender) SendWhatsApp(ctx context.Context, msg whatsapp.WhatsAppMessage) (*whatsapp.SendResult, error) {
	s.messages = append(s.messages, msg)
	return &whatsapp.SendResult{Provider: "twilio", MessageSID: "SM123", Status: "queued"}, nil
}

type webFakeCRM struct {
	customer       *attio.Customer
	notes          []string
	tasks          []attio.Task
	statuses       []string
	optedInUpdates []bool
}

func (c *webFakeCRM) FindCustomerByPhone(ctx context.Context, phone string) (*attio.Customer, error) {
	return c.customer, nil
}

func (c *webFakeCRM) AddNote(ctx context.Context, recordID string, note string) error {
	c.notes = append(c.notes, note)
	return nil
}

func (c *webFakeCRM) CreateTask(ctx context.Context, task attio.Task) error {
	c.tasks = append(c.tasks, task)
	return nil
}

func (c *webFakeCRM) UpdateCustomerWhatsAppStatus(ctx context.Context, recordID string, status string) error {
	c.statuses = append(c.statuses, status)
	return nil
}

func (c *webFakeCRM) UpdateCustomerOptIn(ctx context.Context, recordID string, optedIn bool) error {
	c.optedInUpdates = append(c.optedInUpdates, optedIn)
	return nil
}

func (c *webFakeCRM) UpdatePreferredCategory(ctx context.Context, recordID string, category string) error {
	return nil
}

func newWebhookTestServer(sender *webFakeSender, crm *webFakeCRM, logStore audit.MessageStore) *Server {
	if logStore == nil {
		logStore = audit.NewMemoryMessageStore()
	}
	return &Server{
		config: Config{
			AttioWebhookSecret: "dev-secret",
		},
		workflow: workflows.NewEngine(sender, crm, logStore, idempotency.NewMemoryStore(), workflows.EngineConfig{
			AppBaseURL: "https://example.com",
		}, nil),
	}
}

func TestAttioCustomerSegmentWebhookRejectsInvalidSecret(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := newWebhookTestServer(&webFakeSender{}, &webFakeCRM{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/attio/customer-segment", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.Code)
	}
}

func TestAttioCustomerSegmentWebhookRejectsMalformedJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := newWebhookTestServer(&webFakeSender{}, &webFakeCRM{}, nil)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/attio/customer-segment", strings.NewReader(`{`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Attio-Webhook-Secret", "dev-secret")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.Code)
	}
}

func TestAttioCustomerSegmentWebhookSkipsUnchangedSegment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sender := &webFakeSender{}
	server := newWebhookTestServer(sender, &webFakeCRM{}, nil)
	payload := `{"event_type":"record.updated","record_id":"rec_123","customer":{"phone":"0712345678","opted_in_whatsapp":true},"changes":{"segment":{"old":"Risky","new":"Risky"}}}`
	req := httptest.NewRequest(http.MethodPost, "/webhooks/attio/customer-segment", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Attio-Webhook-Secret", "dev-secret")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("sent messages = %d, want 0", len(sender.messages))
	}
}

func TestAttioCustomerSegmentWebhookSkipsOptOut(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sender := &webFakeSender{}
	server := newWebhookTestServer(sender, &webFakeCRM{}, nil)
	payload := `{"event_type":"record.updated","record_id":"rec_123","customer":{"phone":"0712345678","opted_in_whatsapp":false},"changes":{"segment":{"old":"Active","new":"Risky"}}}`
	req := httptest.NewRequest(http.MethodPost, "/webhooks/attio/customer-segment", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Attio-Webhook-Secret", "dev-secret")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("sent messages = %d, want 0", len(sender.messages))
	}
}

func TestAttioCustomerSegmentWebhookValidRiskyEventSendsMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sender := &webFakeSender{}
	server := newWebhookTestServer(sender, &webFakeCRM{}, nil)
	payload := `{"event_type":"record.updated","record_id":"rec_123","object":"people","customer":{"name":"Brian","phone":"0712345678","segment":"Risky","opted_in_whatsapp":true,"last_product_purchased":"iPhone 13"},"changes":{"segment":{"old":"Active","new":"Risky"}}}`
	req := httptest.NewRequest(http.MethodPost, "/webhooks/attio/customer-segment", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Attio-Webhook-Secret", "dev-secret")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", resp.Code, resp.Body.String())
	}
	if len(sender.messages) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(sender.messages))
	}
	if sender.messages[0].To != "+254712345678" {
		t.Fatalf("To = %q", sender.messages[0].To)
	}
}

func TestTwilioInboundWebhookParsesAndHandlesInterest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sender := &webFakeSender{}
	crm := &webFakeCRM{customer: &attio.Customer{RecordID: "rec_123", Name: "Brian", Phone: "+254712345678"}}
	server := newWebhookTestServer(sender, crm, nil)
	form := url.Values{
		"From":       {"whatsapp:+254712345678"},
		"To":         {"whatsapp:+14155238886"},
		"Body":       {"I need a charger"},
		"MessageSid": {"SMIN"},
	}
	req := httptest.NewRequest(http.MethodPost, "/webhooks/twilio/whatsapp-inbound", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.Code, resp.Body.String())
	}
	if len(crm.notes) != 1 || len(crm.tasks) != 1 {
		t.Fatalf("notes/tasks = %d/%d", len(crm.notes), len(crm.tasks))
	}
	if len(sender.messages) != 1 || !strings.Contains(sender.messages[0].Body, "s=charger") {
		t.Fatalf("sent messages = %+v", sender.messages)
	}
}

func TestTwilioInboundWebhookOptsOutOnStop(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sender := &webFakeSender{}
	crm := &webFakeCRM{customer: &attio.Customer{RecordID: "rec_123", Name: "Brian", Phone: "+254712345678"}}
	server := newWebhookTestServer(sender, crm, nil)
	form := url.Values{
		"From":       {"whatsapp:+254712345678"},
		"Body":       {"STOP"},
		"MessageSid": {"SMIN"},
	}
	req := httptest.NewRequest(http.MethodPost, "/webhooks/twilio/whatsapp-inbound", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}
	if len(crm.optedInUpdates) != 1 || crm.optedInUpdates[0] {
		t.Fatalf("opt-in updates = %+v", crm.optedInUpdates)
	}
}

func TestTwilioStatusWebhookUpdatesMessageStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := audit.NewMemoryMessageStore()
	_, err := store.Record(context.Background(), audit.WhatsAppMessageLog{
		Phone:            "+254712345678",
		Direction:        workflows.DirectionOutbound,
		TwilioMessageSID: "SM123",
		Status:           "sent",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := newWebhookTestServer(&webFakeSender{}, &webFakeCRM{}, store)
	form := url.Values{
		"MessageSid":    {"SM123"},
		"MessageStatus": {"delivered"},
		"To":            {"whatsapp:+254712345678"},
		"From":          {"whatsapp:+14155238886"},
	}
	req := httptest.NewRequest(http.MethodPost, "/webhooks/twilio/whatsapp-status", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := httptest.NewRecorder()

	server.Routes().ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}
	msg, err := store.FindBySID(context.Background(), "SM123")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Status != "delivered" {
		t.Fatalf("message status = %q", msg.Status)
	}
}
