package workflows

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/audit"
	"gadgetconnect/internal/customers"
	"gadgetconnect/internal/idempotency"
	"gadgetconnect/internal/whatsapp"
)

const (
	idempotencyWindow = 24 * time.Hour
	riskyCooldown     = 7 * 24 * time.Hour
	activeCooldown    = 7 * 24 * time.Hour
	lapsedCooldown    = 14 * 24 * time.Hour
	defaultCooldown   = 7 * 24 * time.Hour
)

type EngineConfig struct {
	AppBaseURL        string
	StatusCallbackURL string
	TwilioContentSID  string
	TwilioContentSIDs map[string]string
}

type WorkflowEngine struct {
	sender       whatsapp.WhatsAppSender
	crm          attio.CRMClient
	logger       Logger
	messages     whatsapp.MessageBuilder
	productLinks ProductLinkResolver
	idempotency  idempotency.Store
	messageLog   audit.MessageStore
	config       EngineConfig
	now          func() time.Time
}

func NewEngine(sender whatsapp.WhatsAppSender, crm attio.CRMClient, messageLog audit.MessageStore, idem idempotency.Store, cfg EngineConfig, logger Logger) *WorkflowEngine {
	if logger == nil {
		logger = log.Default()
	}
	return &WorkflowEngine{
		sender:       sender,
		crm:          crm,
		logger:       logger,
		messages:     whatsapp.NewMessageBuilder(),
		productLinks: NewWebsiteProductLinkResolver("https://gadgetconnect.co.ke"),
		idempotency:  idem,
		messageLog:   messageLog,
		config:       cfg,
		now:          time.Now,
	}
}

func (e *WorkflowEngine) HandleSegmentChanged(ctx context.Context, event SegmentChangedEvent) (Result, error) {
	oldSegment := canonicalSegment(event.OldSegment)
	newSegment := canonicalSegment(event.NewSegment)
	if oldSegment != "" && oldSegment == newSegment {
		return skipped("segment unchanged"), nil
	}
	if newSegment == "" {
		return skipped("new segment is empty"), nil
	}

	workflowKey, ok := workflowForSegment(newSegment)
	if !ok {
		return skipped("unsupported segment"), nil
	}

	recordID := firstNonBlank(event.RecordID, event.Customer.RecordID)
	customer := event.Customer
	customer.RecordID = recordID
	customer.Segment = newSegment

	if !customer.OptedInWhatsApp {
		return skipped("customer has not opted into WhatsApp"), nil
	}
	phone, err := customers.NormalizePhone(customer.Phone)
	if err != nil {
		return skipped("phone is missing or invalid"), nil
	}
	customer.Phone = phone

	key := idempotencyKey(recordID, event.EventType, oldSegment, newSegment)
	if key != "" && e.idempotency != nil {
		seen, err := e.idempotency.Seen(ctx, key, idempotencyWindow)
		if err != nil {
			e.logger.Printf("idempotency lookup failed: %v", err)
		} else if seen {
			return Result{Status: "skipped", Skipped: true, Reason: "duplicate event", WorkflowKey: workflowKey}, nil
		}
	}

	if lastSent, _ := e.lastOutboundSentAt(ctx, phone, workflowKey); !lastSent.IsZero() {
		if e.now().Sub(lastSent) < cooldownForSegment(newSegment) {
			return Result{Status: "skipped", Skipped: true, Reason: "cooldown active", WorkflowKey: workflowKey}, nil
		}
	}

	template := e.messages.WorkflowMessage(workflowKey, customer)
	contentSID, contentVariables := e.startConversationContentTemplate(template, customer)
	sendResult, err := e.send(ctx, whatsapp.WhatsAppMessage{
		To:                phone,
		Body:              template.Body,
		TemplateID:        contentSID,
		Variables:         contentVariables,
		StatusCallbackURL: e.statusCallbackURL(),
	})
	if err != nil {
		_, _ = e.recordMessage(ctx, audit.WhatsAppMessageLog{
			AttioRecordID: recordID,
			CustomerName:  customer.Name,
			Phone:         phone,
			Direction:     DirectionOutbound,
			Body:          template.Body,
			WorkflowKey:   workflowKey,
			Segment:       newSegment,
			Status:        "failed",
			ErrorMessage:  err.Error(),
		})
		return Result{Status: "failed", WorkflowKey: workflowKey, Reason: err.Error()}, err
	}

	_, _ = e.recordMessage(ctx, audit.WhatsAppMessageLog{
		AttioRecordID:    recordID,
		CustomerName:     customer.Name,
		Phone:            phone,
		Direction:        DirectionOutbound,
		Body:             template.Body,
		WorkflowKey:      workflowKey,
		Segment:          newSegment,
		TwilioMessageSID: sendResult.MessageSID,
		MessageID:        sendResult.MessageSID,
		Status:           firstNonBlank(sendResult.Status, "sent"),
	})

	if e.crm != nil && recordID != "" {
		if err := e.crm.UpdateCustomerWhatsAppStatus(ctx, recordID, "Sent"); err != nil {
			e.logger.Printf("attio status update failed: %v", err)
		}
		if updater, ok := e.crm.(interface {
			UpdateLastWhatsAppSent(context.Context, string, time.Time) error
		}); ok {
			if err := updater.UpdateLastWhatsAppSent(ctx, recordID, e.now().UTC()); err != nil {
				e.logger.Printf("attio last sent update failed: %v", err)
			}
		}
	}
	if key != "" && e.idempotency != nil {
		if err := e.idempotency.Mark(ctx, key); err != nil {
			e.logger.Printf("idempotency mark failed: %v", err)
		}
	}

	return Result{Status: "sent", WorkflowKey: workflowKey, MessageSID: sendResult.MessageSID}, nil
}

func (e *WorkflowEngine) HandleInboundReply(ctx context.Context, inbound InboundMessage) (Result, error) {
	phone, err := customers.NormalizePhone(inbound.From)
	if err != nil {
		return Result{Status: "ignored", Skipped: true, Reason: "invalid sender phone"}, nil
	}
	intent := ClassifyReply(inbound.Body)
	customer := &attio.Customer{Phone: phone, Name: inbound.ProfileName}
	if e.crm != nil {
		found, err := e.crm.FindCustomerByPhone(ctx, phone)
		if err != nil {
			e.logger.Printf("attio customer lookup failed: %v", err)
		} else if found != nil {
			customer = found
			if customer.Phone == "" {
				customer.Phone = phone
			}
		}
	}

	_, _ = e.recordMessage(ctx, audit.WhatsAppMessageLog{
		AttioRecordID:    customer.RecordID,
		CustomerName:     customer.Name,
		Phone:            phone,
		Direction:        DirectionInbound,
		Body:             inbound.Body,
		MediaURL:         inbound.MediaURL,
		Intent:           string(intent.Type),
		TwilioMessageSID: inbound.MessageSID,
		MessageID:        inbound.MessageSID,
		Status:           "received",
	})

	recordID := customer.RecordID
	name := firstNonBlank(customer.Name, inbound.ProfileName, "there")
	note := fmt.Sprintf("WhatsApp reply from %s\nIntent: %s\nMessage: %s", phone, intent.Type, strings.TrimSpace(inbound.Body))
	e.addNote(ctx, recordID, note)
	if updater, ok := e.crm.(interface {
		UpdateLastWhatsAppReply(context.Context, string, time.Time) error
	}); ok && recordID != "" {
		if err := updater.UpdateLastWhatsAppReply(ctx, recordID, e.now().UTC()); err != nil {
			e.logger.Printf("attio reply timestamp update failed: %v", err)
		}
	}

	result := Result{Status: "received", Intent: string(intent.Type), Category: intent.Category}
	switch intent.Type {
	case IntentOptOut:
		e.updateOptOut(ctx, recordID)
		body := e.messages.OptOutConfirmation(name)
		sendResult, sendErr := e.sendAndLog(ctx, customer, phone, body, WorkflowOptOut, string(intent.Type), "")
		if sendErr != nil {
			e.logger.Printf("opt-out confirmation send failed: %v", sendErr)
		} else if sendResult != nil {
			result.MessageSID = sendResult.MessageSID
		}
		result.WorkflowKey = WorkflowOptOut
	case IntentProductCategoryRequest:
		e.updateStatus(ctx, recordID, "Interested")
		e.updatePreferredCategory(ctx, recordID, intent.Category)
		e.createTask(ctx, attio.Task{
			RecordID:    recordID,
			Title:       "Send product options",
			Body:        "Customer requested " + intent.Category + " via WhatsApp.\n\nReply: " + inbound.Body,
			Priority:    "normal",
			WorkflowKey: WorkflowProductRecommendation,
			DueAt:       e.now().Add(2 * time.Hour),
		})
		link := e.productLinks.CategoryLink(intent.Category)
		body := e.messages.ProductCategoryReply(name, intent.Category, link)
		sendResult, sendErr := e.sendAndLog(ctx, customer, phone, body, WorkflowProductRecommendation, string(intent.Type), "")
		if sendErr != nil {
			e.logger.Printf("product recommendation send failed: %v", sendErr)
		} else if sendResult != nil {
			result.MessageSID = sendResult.MessageSID
		}
		result.WorkflowKey = WorkflowProductRecommendation
	case IntentBuyingIntent:
		e.updateStatus(ctx, recordID, "Interested")
		e.createTask(ctx, attio.Task{
			RecordID:    recordID,
			Title:       "Follow up WhatsApp buying intent",
			Body:        "Customer showed buying intent.\n\nReply: " + inbound.Body,
			Priority:    "normal",
			WorkflowKey: WorkflowInboundInterestHandoff,
			DueAt:       e.now().Add(2 * time.Hour),
		})
		body := e.messages.InterestHandoff(name)
		sendResult, sendErr := e.sendAndLog(ctx, customer, phone, body, WorkflowInboundInterestHandoff, string(intent.Type), "")
		if sendErr != nil {
			e.logger.Printf("interest handoff send failed: %v", sendErr)
		} else if sendResult != nil {
			result.MessageSID = sendResult.MessageSID
		}
		result.WorkflowKey = WorkflowInboundInterestHandoff
	case IntentSupportIssue:
		e.updateStatus(ctx, recordID, "Needs Support")
		e.createTask(ctx, attio.Task{
			RecordID:    recordID,
			Title:       "Urgent WhatsApp support follow-up",
			Body:        "Customer reported a support issue.\n\nReply: " + inbound.Body,
			Priority:    "urgent",
			WorkflowKey: WorkflowRepairServiceFollowup,
			DueAt:       e.now().Add(time.Hour),
		})
		body := e.messages.SupportHandoff(name)
		sendResult, sendErr := e.sendAndLog(ctx, customer, phone, body, WorkflowRepairServiceFollowup, string(intent.Type), "")
		if sendErr != nil {
			e.logger.Printf("support handoff send failed: %v", sendErr)
		} else if sendResult != nil {
			result.MessageSID = sendResult.MessageSID
		}
		result.WorkflowKey = WorkflowRepairServiceFollowup
	default:
		e.updateStatus(ctx, recordID, "Replied")
		e.createTask(ctx, attio.Task{
			RecordID:    recordID,
			Title:       "Review WhatsApp reply",
			Body:        "Customer replied via WhatsApp.\n\nReply: " + inbound.Body,
			Priority:    "normal",
			WorkflowKey: WorkflowInboundInterestHandoff,
			DueAt:       e.now().Add(24 * time.Hour),
		})
		body := e.messages.UnknownReply(name)
		sendResult, sendErr := e.sendAndLog(ctx, customer, phone, body, WorkflowInboundInterestHandoff, string(intent.Type), "")
		if sendErr != nil {
			e.logger.Printf("fallback reply send failed: %v", sendErr)
		} else if sendResult != nil {
			result.MessageSID = sendResult.MessageSID
		}
		result.WorkflowKey = WorkflowInboundInterestHandoff
	}

	return result, nil
}

func (e *WorkflowEngine) HandleStatusCallback(ctx context.Context, status StatusCallback) (Result, error) {
	messageSID := strings.TrimSpace(status.MessageSID)
	if messageSID == "" {
		return Result{Status: "ignored", Skipped: true, Reason: "missing MessageSid"}, nil
	}
	now := e.now().UTC()
	var deliveredAt, readAt *time.Time
	switch strings.ToLower(strings.TrimSpace(status.MessageStatus)) {
	case "delivered":
		deliveredAt = &now
	case "read":
		readAt = &now
	}
	errorText := firstNonBlank(status.ErrorMessage, status.ErrorCode)
	if e.messageLog != nil {
		if existing, err := e.messageLog.FindBySID(ctx, messageSID); err != nil {
			e.logger.Printf("message status lookup failed: %v", err)
		} else if existing == nil {
			e.logger.Printf("twilio status callback for unknown MessageSid %s", messageSID)
		} else if e.crm != nil && existing.AttioRecordID != "" {
			if updater, ok := e.crm.(interface {
				UpdateWhatsAppDelivery(context.Context, string, attio.DeliveryUpdate) error
			}); ok {
				update := attio.DeliveryUpdate{Status: status.MessageStatus, FailedReason: errorText}
				if deliveredAt != nil {
					update.DeliveredAt = *deliveredAt
				}
				if readAt != nil {
					update.ReadAt = *readAt
				}
				if err := updater.UpdateWhatsAppDelivery(ctx, existing.AttioRecordID, update); err != nil {
					e.logger.Printf("attio delivery update failed: %v", err)
				}
			}
		}
		if err := e.messageLog.UpdateStatus(ctx, messageSID, status.MessageStatus, errorText, deliveredAt, readAt); err != nil {
			e.logger.Printf("message status update failed: %v", err)
		}
	}
	return Result{Status: "received", WorkflowKey: WorkflowDeliveryStatusLogging, MessageSID: messageSID}, nil
}

func (e *WorkflowEngine) send(ctx context.Context, msg whatsapp.WhatsAppMessage) (*whatsapp.SendResult, error) {
	if e.sender == nil {
		return nil, fmt.Errorf("whatsapp sender is not configured")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return e.sender.SendWhatsApp(sendCtx, msg)
}

func (e *WorkflowEngine) sendAndLog(ctx context.Context, customer *attio.Customer, phone, body, workflowKey, intent, mediaURL string) (*whatsapp.SendResult, error) {
	sendResult, err := e.send(ctx, whatsapp.WhatsAppMessage{
		To:                phone,
		Body:              body,
		MediaURL:          mediaURL,
		StatusCallbackURL: e.statusCallbackURL(),
	})
	entry := audit.WhatsAppMessageLog{
		AttioRecordID: firstNonBlank(customer.RecordID),
		CustomerName:  firstNonBlank(customer.Name),
		Phone:         phone,
		Direction:     DirectionOutbound,
		Body:          body,
		MediaURL:      mediaURL,
		WorkflowKey:   workflowKey,
		Intent:        intent,
		Status:        "sent",
	}
	if err != nil {
		entry.Status = "failed"
		entry.ErrorMessage = err.Error()
		_, _ = e.recordMessage(ctx, entry)
		return nil, err
	}
	if sendResult != nil {
		entry.TwilioMessageSID = sendResult.MessageSID
		entry.MessageID = sendResult.MessageSID
		entry.Status = firstNonBlank(sendResult.Status, "sent")
	}
	_, _ = e.recordMessage(ctx, entry)
	if updater, ok := e.crm.(interface {
		UpdateLastWhatsAppSent(context.Context, string, time.Time) error
	}); ok && customer.RecordID != "" {
		if err := updater.UpdateLastWhatsAppSent(ctx, customer.RecordID, e.now().UTC()); err != nil {
			e.logger.Printf("attio last sent update failed: %v", err)
		}
	}
	return sendResult, nil
}

func (e *WorkflowEngine) recordMessage(ctx context.Context, msg audit.WhatsAppMessageLog) (int64, error) {
	if e.messageLog == nil {
		return 0, nil
	}
	now := e.now().UTC()
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = msg.CreatedAt
	}
	id, err := e.messageLog.Record(ctx, msg)
	if err != nil {
		e.logger.Printf("whatsapp message log failed: %v", err)
	}
	return id, err
}

func (e *WorkflowEngine) lastOutboundSentAt(ctx context.Context, phone, workflowKey string) (time.Time, error) {
	if e.messageLog == nil {
		return time.Time{}, nil
	}
	return e.messageLog.LastOutboundSentAt(ctx, phone, []string{workflowKey})
}

func (e *WorkflowEngine) statusCallbackURL() string {
	if url := strings.TrimSpace(e.config.StatusCallbackURL); url != "" {
		return url
	}
	base := strings.TrimRight(strings.TrimSpace(e.config.AppBaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/webhooks/twilio/whatsapp-status"
}

func (e *WorkflowEngine) startConversationContentTemplate(template whatsapp.MessageTemplate, customer attio.Customer) (string, map[string]string) {
	variables := e.startConversationVariables(template, customer)
	if contentSID := strings.TrimSpace(template.TemplateID); contentSID != "" {
		return contentSID, variables
	}
	if contentSID := strings.TrimSpace(e.config.TwilioContentSIDs[template.Key]); contentSID != "" {
		return contentSID, variables
	}
	if contentSID := strings.TrimSpace(e.config.TwilioContentSID); contentSID != "" {
		return contentSID, variables
	}
	return "", variables
}

func (e *WorkflowEngine) startConversationVariables(template whatsapp.MessageTemplate, customer attio.Customer) map[string]string {
	variables := copyStringMap(template.Variables)
	if variables == nil {
		variables = map[string]string{}
	}
	switch template.Key {
	case WorkflowRiskCustomerRecovery, WorkflowLapsedCustomerReactivation, workflowNewCustomerWelcome, workflowVIPAssistance:
		setVariable(variables, "2", productSearchQuery(customer))
	case WorkflowActiveCustomerUpsell:
		setVariable(variables, "2", productLabel(customer))
		setVariable(variables, "3", productSearchQuery(customer))
	}
	return variables
}

func productLabel(customer attio.Customer) string {
	if product := strings.TrimSpace(customer.LastProductPurchased); product != "" {
		return product
	}
	return "your device"
}

func productSearchQuery(customer attio.Customer) string {
	category := CanonicalCategory(firstNonBlank(customer.PreferredCategory, customer.LastProductPurchased))
	if category == "" {
		category = "accessories"
	}
	return url.QueryEscape(category)
}

func setVariable(values map[string]string, key, value string) {
	if len(values) == 0 || strings.TrimSpace(key) == "" {
		return
	}
	values[key] = strings.TrimSpace(value)
}

func copyStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return copied
}

func (e *WorkflowEngine) addNote(ctx context.Context, recordID, note string) {
	if e.crm == nil || recordID == "" {
		return
	}
	if err := e.crm.AddNote(ctx, recordID, note); err != nil {
		e.logger.Printf("attio note create failed: %v", err)
	}
}

func (e *WorkflowEngine) updateStatus(ctx context.Context, recordID, status string) {
	if e.crm == nil || recordID == "" {
		return
	}
	if err := e.crm.UpdateCustomerWhatsAppStatus(ctx, recordID, status); err != nil {
		e.logger.Printf("attio status update failed: %v", err)
	}
}

func (e *WorkflowEngine) updateOptOut(ctx context.Context, recordID string) {
	if e.crm == nil || recordID == "" {
		return
	}
	if err := e.crm.UpdateCustomerOptIn(ctx, recordID, false); err != nil {
		e.logger.Printf("attio opt-out update failed: %v", err)
	}
	e.updateStatus(ctx, recordID, "Opted Out")
}

func (e *WorkflowEngine) updatePreferredCategory(ctx context.Context, recordID, category string) {
	if e.crm == nil || recordID == "" || category == "" {
		return
	}
	if err := e.crm.UpdatePreferredCategory(ctx, recordID, category); err != nil {
		e.logger.Printf("attio preferred category update failed: %v", err)
	}
}

func (e *WorkflowEngine) createTask(ctx context.Context, task attio.Task) {
	if e.crm == nil || task.RecordID == "" {
		return
	}
	if err := e.crm.CreateTask(ctx, task); err != nil {
		e.logger.Printf("attio task create failed: %v", err)
	}
}

func workflowForSegment(segment string) (string, bool) {
	switch canonicalSegment(segment) {
	case "Risky":
		return WorkflowRiskCustomerRecovery, true
	case "Lapsed":
		return WorkflowLapsedCustomerReactivation, true
	case "Active":
		return WorkflowActiveCustomerUpsell, true
	case "VIP":
		return workflowVIPAssistance, true
	case "New":
		return workflowNewCustomerWelcome, true
	default:
		return "", false
	}
}

func cooldownForSegment(segment string) time.Duration {
	switch canonicalSegment(segment) {
	case "Risky":
		return riskyCooldown
	case "Active":
		return activeCooldown
	case "Lapsed":
		return lapsedCooldown
	default:
		return defaultCooldown
	}
}

func canonicalSegment(segment string) string {
	switch strings.ToLower(strings.TrimSpace(segment)) {
	case "active":
		return "Active"
	case "risky", "risk", "at risk", "at-risk":
		return "Risky"
	case "lapsed":
		return "Lapsed"
	case "vip":
		return "VIP"
	case "new":
		return "New"
	default:
		return strings.TrimSpace(segment)
	}
}

func idempotencyKey(recordID, eventType, oldSegment, newSegment string) string {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return ""
	}
	return strings.Join([]string{recordID, strings.TrimSpace(eventType), canonicalSegment(oldSegment), canonicalSegment(newSegment)}, "|")
}

func skipped(reason string) Result {
	return Result{Status: "skipped", Skipped: true, Reason: reason}
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
