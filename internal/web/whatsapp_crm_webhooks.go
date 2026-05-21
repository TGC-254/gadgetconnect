package web

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/workflows"

	"github.com/gin-gonic/gin"
)

const webhookMaxBodyBytes = 1 << 20

func (s *Server) handleAttioCustomerSegmentWebhook(c *gin.Context) {
	if !s.authorizeAttioCustomerSegmentWebhook(c) {
		return
	}

	var payload map[string]interface{}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, webhookMaxBodyBytes))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json: " + err.Error()})
		return
	}

	event := extractSegmentChangedEvent(payload, s.config)
	result, err := s.workflow.HandleSegmentChanged(c.Request.Context(), event)
	if err != nil {
		log.Printf("attio customer segment workflow failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"status":       result.Status,
			"workflow_key": result.WorkflowKey,
			"error":        err.Error(),
		})
		return
	}
	status := http.StatusOK
	if result.Status == "sent" {
		status = http.StatusAccepted
	}
	c.JSON(status, result)
}

func (s *Server) handleTwilioWhatsAppInboundWebhook(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, webhookMaxBodyBytes)
	if !s.authorizeTwilioCRMWebhook(c) {
		return
	}
	if err := c.Request.ParseForm(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	inbound := extractTwilioInbound(c.Request.PostForm)
	if inbound.From == "" && inbound.MessageSID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "twilio inbound payload is missing From and MessageSid"})
		return
	}

	result, err := s.workflow.HandleInboundReply(c.Request.Context(), inbound)
	if err != nil {
		log.Printf("twilio inbound workflow failed: %v", err)
	}
	c.JSON(http.StatusOK, gin.H{
		"status":       result.Status,
		"intent":       result.Intent,
		"category":     result.Category,
		"workflow_key": result.WorkflowKey,
		"message_sid":  result.MessageSID,
		"error":        errorString(err),
	})
}

func (s *Server) handleTwilioWhatsAppStatusWebhook(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, webhookMaxBodyBytes)
	if !s.authorizeTwilioCRMWebhook(c) {
		return
	}
	if err := c.Request.ParseForm(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	status := workflows.StatusCallback{
		MessageSID:    firstNonBlank(c.PostForm("MessageSid"), c.PostForm("SmsMessageSid")),
		MessageStatus: firstNonBlank(c.PostForm("MessageStatus"), c.PostForm("SmsStatus")),
		To:            c.PostForm("To"),
		From:          c.PostForm("From"),
		ErrorCode:     c.PostForm("ErrorCode"),
		ErrorMessage:  c.PostForm("ErrorMessage"),
	}
	result, err := s.workflow.HandleStatusCallback(c.Request.Context(), status)
	if err != nil {
		log.Printf("twilio status workflow failed: %v", err)
	}
	c.JSON(http.StatusOK, gin.H{
		"status":         result.Status,
		"workflow_key":   result.WorkflowKey,
		"message_sid":    result.MessageSID,
		"message_status": status.MessageStatus,
		"error":          errorString(err),
	})
}

func (s *Server) authorizeAttioCustomerSegmentWebhook(c *gin.Context) bool {
	secret := firstNonBlank(s.config.AttioWebhookSecret, s.config.AttioWebhookToken)
	candidate := strings.TrimSpace(c.GetHeader("X-Attio-Webhook-Secret"))
	if secret == "" || candidate == "" || subtle.ConstantTimeCompare([]byte(candidate), []byte(secret)) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid attio webhook secret"})
		return false
	}
	return true
}

func (s *Server) authorizeTwilioCRMWebhook(c *gin.Context) bool {
	if secret := strings.TrimSpace(s.config.TwilioInboundWebhookSecret); secret != "" {
		candidate := strings.TrimSpace(c.GetHeader("X-Twilio-Inbound-Webhook-Secret"))
		if candidate != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(secret)) == 1 {
			return true
		}
	}
	if c.GetHeader("X-Twilio-Signature") != "" {
		return s.authorizeTwilioWebhook(c)
	}
	if s.config.TwilioWebhookAuthToken == "" || isLocalRequest(c.Request) {
		return true
	}
	return s.authorizeTwilioWebhook(c)
}

func isLocalRequest(r *http.Request) bool {
	host := r.Host
	if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
		host = forwarded
	}
	host = strings.Split(host, ":")[0]
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func extractSegmentChangedEvent(payload map[string]interface{}, cfg Config) workflows.SegmentChangedEvent {
	customerPayload := payload["customer"]
	if customerPayload == nil {
		customerPayload = payload
	}
	oldSegment, newSegment := extractSegmentChange(payload)
	oldSegment = firstNonBlank(oldSegment, lookupString(payload, "old_segment", "previous_segment"))
	newSegment = firstNonBlank(newSegment, lookupString(payload, "new_segment", "current_segment"))
	customer := attio.Customer{
		RecordID:             lookupString(payload, "record_id", "attio_record_id", "person_id", "attio_person_id"),
		ObjectSlug:           firstNonBlank(lookupString(payload, "object", "object_slug"), cfg.CustomerActionObject),
		Name:                 lookupString(customerPayload, "name", "customer_name", "full_name"),
		Phone:                lookupString(customerPayload, "whatsapp_phone", "whatsapp_number", "phone", "phone_number", "mobile"),
		Segment:              lookupString(customerPayload, "segment", "customer_segment"),
		OptedInWhatsApp:      lookupBool(customerPayload, "opted_in_whatsapp", "whatsapp_opt_in", "whatsapp_opted_in", "whatsapp opt in"),
		LastPurchaseDate:     lookupString(customerPayload, "last_purchase_date"),
		PreferredCategory:    lookupString(customerPayload, "preferred_category"),
		LastProductPurchased: lookupString(customerPayload, "last_product_purchased", "last_product_bought"),
	}
	customer.LastWhatsAppSentAt = lookupTime(customerPayload, "last_whatsapp_sent_at")
	return workflows.SegmentChangedEvent{
		EventType:  lookupString(payload, "event_type", "type", "event"),
		RecordID:   customer.RecordID,
		ObjectSlug: customer.ObjectSlug,
		Customer:   customer,
		OldSegment: oldSegment,
		NewSegment: newSegment,
		Raw:        payload,
	}
}

func extractSegmentChange(payload map[string]interface{}) (oldSegment, newSegment string) {
	changes, ok := payload["changes"].(map[string]interface{})
	if !ok {
		return "", ""
	}
	for key, raw := range changes {
		if normalizeKey(key) != "segment" && normalizeKey(key) != "customersegment" {
			continue
		}
		change, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		return valueToString(change["old"]), valueToString(change["new"])
	}
	return "", ""
}

func extractTwilioInbound(form url.Values) workflows.InboundMessage {
	numMedia, _ := strconv.Atoi(firstNonBlank(form.Get("NumMedia"), "0"))
	return workflows.InboundMessage{
		From:             form.Get("From"),
		To:               form.Get("To"),
		Body:             form.Get("Body"),
		MessageSID:       firstNonBlank(form.Get("MessageSid"), form.Get("SmsMessageSid")),
		ProfileName:      form.Get("ProfileName"),
		WaID:             form.Get("WaId"),
		NumMedia:         numMedia,
		MediaURL:         form.Get("MediaUrl0"),
		MediaContentType: form.Get("MediaContentType0"),
	}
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
