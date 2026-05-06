package web

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gadgetconnect/internal/twilio"

	"github.com/gin-gonic/gin"
)

type twilioWhatsAppEvent struct {
	MessageSID      string
	AccountSID      string
	From            string
	To              string
	Body            string
	MessageStatus   string
	ConversationSID string
	ProfileName     string
}

func (s *Server) handleTwilioWhatsAppWebhook(c *gin.Context) {
	if !s.authorizeTwilioWebhook(c) {
		return
	}

	if err := c.Request.ParseForm(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	event := extractTwilioWhatsAppEvent(c.Request.PostForm)
	if event.MessageSID == "" && event.From == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "twilio message payload is missing MessageSid and From"})
		return
	}

	intent := inferWhatsAppIntent(event.Body)
	updateErr := s.updateAttioFromTwilioEvent(event, intent)
	if updateErr != nil {
		log.Printf("twilio webhook attio update failed: %v", updateErr)
	}

	c.JSON(http.StatusOK, gin.H{
		"status":        "received",
		"message_sid":   event.MessageSID,
		"intent":        intent,
		"attio_updated": updateErr == nil,
		"attio_error":   errorString(updateErr),
	})
}

func (s *Server) authorizeTwilioWebhook(c *gin.Context) bool {
	token := strings.TrimSpace(s.config.TwilioWebhookAuthToken)
	if token == "" {
		return true
	}
	if twilio.ValidateWebhookSignature(token, c.GetHeader("X-Twilio-Signature"), requestPublicURL(c), c.Request.PostForm) {
		return true
	}

	// ParseForm is needed for signature validation; do it lazily so normal
	// requests do not pay the cost twice.
	if len(c.Request.PostForm) == 0 {
		_ = c.Request.ParseForm()
	}
	if twilio.ValidateWebhookSignature(token, c.GetHeader("X-Twilio-Signature"), requestPublicURL(c), c.Request.PostForm) {
		return true
	}

	c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid twilio signature"})
	return false
}

func extractTwilioWhatsAppEvent(form url.Values) twilioWhatsAppEvent {
	return twilioWhatsAppEvent{
		MessageSID:      firstNonBlank(form.Get("MessageSid"), form.Get("SmsMessageSid")),
		AccountSID:      form.Get("AccountSid"),
		From:            form.Get("From"),
		To:              form.Get("To"),
		Body:            form.Get("Body"),
		MessageStatus:   firstNonBlank(form.Get("MessageStatus"), form.Get("SmsStatus")),
		ConversationSID: firstNonBlank(form.Get("ConversationSid"), form.Get("MessagingServiceSid"), form.Get("MessageSid")),
		ProfileName:     form.Get("ProfileName"),
	}
}

func (s *Server) updateAttioFromTwilioEvent(event twilioWhatsAppEvent, intent string) error {
	recordID, objectSlug, err := s.findAttioRecordForPhone(event.From)
	if err != nil {
		return err
	}
	if recordID == "" {
		return fmt.Errorf("no Attio customer matched WhatsApp sender %s", event.From)
	}

	values := map[string]interface{}{
		"last_whatsapp_reply_at": time.Now().Format(time.RFC3339),
		"whatsapp_intent":        intent,
		"conversation_sid":       event.ConversationSID,
		"last_whatsapp_message":  event.Body,
	}
	if event.MessageSID != "" {
		values["last_twilio_message_sid"] = event.MessageSID
	}
	if event.MessageStatus != "" {
		values["last_whatsapp_status"] = event.MessageStatus
	}
	if err := s.attio.UpdateRecord(objectSlug, recordID, values); err != nil {
		return err
	}
	note := fmt.Sprintf("From: %s\nIntent: %s\nMessage: %s", event.From, intent, event.Body)
	if err := s.attio.CreateNote(objectSlug, recordID, "WhatsApp Reply", note); err != nil {
		log.Printf("twilio webhook note create failed: %v", err)
	}
	return nil
}

func (s *Server) findAttioRecordForPhone(phone string) (recordID string, objectSlug string, err error) {
	objectSlug = firstNonBlank(s.config.CustomerActionObject, "customers")
	digits := twilio.PhoneDigits(phone)
	if digits == "" {
		return "", objectSlug, nil
	}

	candidates := []string{digits, "+" + digits, "whatsapp:+" + digits}
	for _, attr := range []string{"phone", "whatsapp_number"} {
		for _, candidate := range candidates {
			record, findErr := s.attio.FindRecordByAttribute(objectSlug, attr, candidate)
			if findErr != nil {
				log.Printf("attio lookup by %s failed: %v", attr, findErr)
				continue
			}
			if id := attioRecordID(record); id != "" {
				return id, objectSlug, nil
			}
		}
	}
	return "", objectSlug, nil
}

func attioRecordID(record map[string]interface{}) string {
	if record == nil {
		return ""
	}
	id, ok := record["id"].(map[string]interface{})
	if !ok {
		return ""
	}
	return valueToString(id["record_id"])
}

func inferWhatsAppIntent(body string) string {
	body = strings.ToLower(body)
	switch {
	case containsAnyText(body, "repair", "fix", "broken", "screen", "battery", "warranty"):
		return "repair"
	case containsAnyText(body, "price", "how much", "cost", "quote"):
		return "price"
	case containsAnyText(body, "charger", "case", "protector", "cable", "accessory", "earbuds"):
		return "accessory"
	case containsAnyText(body, "complaint", "bad", "angry", "refund", "return", "not working"):
		return "complaint"
	case containsAnyText(body, "refer", "friend", "brother", "sister", "colleague"):
		return "referral"
	default:
		return "unknown"
	}
}

func containsAnyText(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

func requestPublicURL(c *gin.Context) string {
	scheme := firstNonBlank(c.GetHeader("X-Forwarded-Proto"), "https")
	if c.Request.TLS != nil {
		scheme = "https"
	}
	host := firstNonBlank(c.GetHeader("X-Forwarded-Host"), c.Request.Host)
	return scheme + "://" + host + c.Request.URL.RequestURI()
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
