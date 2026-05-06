package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gadgetconnect/internal/messaging"
	"gadgetconnect/internal/twilio"
	"gadgetconnect/internal/zoho"

	"github.com/gin-gonic/gin"
)

type customerActionRequest struct {
	AttioRecordID     string
	AttioObject       string
	ZohoCustomerID    string
	Name              string
	Phone             string
	Email             string
	LTV               float64
	Segment           string
	CustomerStatus    string
	DoNotContact      string
	LastInteractionAt time.Time
	Raw               map[string]interface{}
}

type CustomerActionDecision struct {
	Action             string  `json:"action"`
	Confidence         float64 `json:"confidence"`
	TemplateRequired   bool    `json:"template_required"`
	Template           string  `json:"template,omitempty"`
	RecommendedProduct string  `json:"recommended_product,omitempty"`
	LastProductBought  string  `json:"last_product_bought,omitempty"`
	ProductCategory    string  `json:"product_category,omitempty"`
	Reason             string  `json:"reason"`
	BotGrade           string  `json:"bot_grade"`
	ZohoCustomerID     string  `json:"zoho_customer_id,omitempty"`
}

type customerActionResponse struct {
	CustomerActionDecision
	AttioUpdated bool   `json:"attio_updated"`
	AttioError   string `json:"attio_error,omitempty"`
}

type customerContext struct {
	ZohoCustomerID   string
	LastProduct      string
	ProductCategory  string
	TotalSpent       float64
	PurchaseCount    int
	LastPurchaseDate time.Time
	HasZohoMatch     bool
}

func (s *Server) handleCustomerActionCheck(c *gin.Context) {
	if !s.authorizeAttioWebhook(c) {
		return
	}

	var payload map[string]interface{}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json: " + err.Error()})
		return
	}

	req := extractCustomerActionRequest(payload, s.config)
	ctx, err := s.enrichCustomerAction(req)
	if err != nil {
		log.Printf("customer action enrichment failed: %v", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	decision := decideCustomerAction(req, ctx)
	resp := customerActionResponse{CustomerActionDecision: decision}

	if updateErr := s.updateAttioRecommendation(req, decision); updateErr != nil {
		log.Printf("customer action attio update failed: %v", updateErr)
		resp.AttioError = updateErr.Error()
	} else if req.AttioRecordID != "" || req.ZohoCustomerID != "" {
		resp.AttioUpdated = true
	}

	c.JSON(http.StatusOK, resp)
}

func extractCustomerActionRequest(payload map[string]interface{}, cfg Config) customerActionRequest {
	req := customerActionRequest{
		AttioRecordID:  lookupString(payload, "attio_record_id", "record_id", "person_id", "attio_person_id"),
		AttioObject:    firstNonBlank(lookupString(payload, "attio_object", "object", "object_slug"), cfg.CustomerActionObject),
		ZohoCustomerID: lookupString(payload, "zoho_customer_id", "customer_id"),
		Name:           lookupString(payload, "name", "customer_name", "full_name"),
		Phone:          lookupString(payload, "whatsapp_number", "whatsapp", "phone", "phone_number", "mobile"),
		Email:          lookupString(payload, "email", "email_address"),
		LTV:            lookupFloat(payload, "ltv", "lifetime_value", "lifetime_spend", "total_spent"),
		Segment:        lookupString(payload, "segment", "customer_segment", "risk_level"),
		CustomerStatus: lookupString(payload, "customer_status", "status"),
		DoNotContact:   lookupString(payload, "do_not_contact", "dnc"),
		Raw:            payload,
	}
	req.LastInteractionAt = lookupTime(payload, "last_interaction_at", "last_whatsapp_reply_at", "last_whatsapp_interaction_date")
	return req
}

func (s *Server) enrichCustomerAction(req customerActionRequest) (customerContext, error) {
	ctx := customerContext{ZohoCustomerID: req.ZohoCustomerID}
	if strings.TrimSpace(ctx.ZohoCustomerID) == "" {
		contact, err := s.findZohoContact(req)
		if err != nil {
			return ctx, err
		}
		if contact != nil {
			ctx.ZohoCustomerID = contact.ID
			ctx.HasZohoMatch = true
		}
	} else {
		ctx.HasZohoMatch = true
	}
	if strings.TrimSpace(ctx.ZohoCustomerID) == "" {
		return ctx, nil
	}

	orders, err := s.zoho.FetchSalesOrdersForCustomer(ctx.ZohoCustomerID)
	if err != nil {
		return ctx, fmt.Errorf("fetching Zoho purchase context for %s: %w", ctx.ZohoCustomerID, err)
	}
	if len(orders) == 0 {
		return ctx, nil
	}

	for _, order := range orders {
		ctx.TotalSpent += order.GrandTotal
	}
	ctx.PurchaseCount = len(orders)
	latest := latestZohoOrder(orders)
	ctx.LastPurchaseDate = latest.CreatedTime
	ctx.LastProduct = firstOrderProduct(latest)
	ctx.ProductCategory = string(messaging.InferCategory(ctx.LastProduct))
	return ctx, nil
}

func (s *Server) findZohoContact(req customerActionRequest) (*zoho.Contact, error) {
	phone := twilio.PhoneDigits(req.Phone)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	name := normalizeComparable(req.Name)
	if phone == "" && email == "" && name == "" {
		return nil, nil
	}

	contacts, err := s.zoho.FetchContacts()
	if err != nil {
		return nil, fmt.Errorf("fetching Zoho contacts for customer lookup: %w", err)
	}
	for _, contact := range contacts {
		if phone != "" && twilio.PhoneDigits(contact.Phone) == phone {
			return &contact, nil
		}
	}
	for _, contact := range contacts {
		if email != "" && strings.EqualFold(contact.Email, email) {
			return &contact, nil
		}
	}
	for _, contact := range contacts {
		if name != "" && normalizeComparable(contact.Name) == name {
			return &contact, nil
		}
	}
	return nil, nil
}

func decideCustomerAction(req customerActionRequest, ctx customerContext) CustomerActionDecision {
	if isYes(req.DoNotContact) {
		return CustomerActionDecision{
			Action:     "do_nothing",
			Confidence: 0,
			Reason:     "Customer is marked do_not_contact.",
			BotGrade:   "Hold",
		}
	}
	if twilio.PhoneDigits(req.Phone) == "" {
		return CustomerActionDecision{
			Action:     "create_human_task",
			Confidence: 0.2,
			Reason:     "No usable phone number was provided by Attio.",
			BotGrade:   "Hold",
		}
	}
	if !ctx.HasZohoMatch {
		return CustomerActionDecision{
			Action:     "create_human_task",
			Confidence: 0.35,
			Reason:     "Could not match this Attio record to a Zoho customer by ID, phone, email, or name.",
			BotGrade:   "C",
		}
	}
	if strings.TrimSpace(ctx.LastProduct) == "" {
		return CustomerActionDecision{
			Action:         "create_human_task",
			Confidence:     0.42,
			Reason:         "Zoho customer was found, but paid invoice history did not include a last product.",
			BotGrade:       "C",
			ZohoCustomerID: ctx.ZohoCustomerID,
		}
	}

	recommendation := firstRecommendation(ctx.LastProduct)
	status := firstNonBlank(req.CustomerStatus, req.Segment)
	staleInteraction := req.LastInteractionAt.IsZero() || time.Since(req.LastInteractionAt) > 90*24*time.Hour
	risky := isRiskySegment(status) || staleInteraction

	confidence := 0.55
	if ctx.HasZohoMatch {
		confidence += 0.12
	}
	if ctx.LastProduct != "" {
		confidence += 0.12
	}
	if req.LTV >= 50000 || ctx.TotalSpent >= 50000 {
		confidence += 0.08
	}
	if risky {
		confidence += 0.08
	}
	confidence = math.Min(0.95, roundFloat(confidence, 2))

	action := "start_whatsapp_conversation"
	if confidence < 0.6 {
		action = "create_human_task"
	}

	reason := fmt.Sprintf("Bought %s", ctx.LastProduct)
	if !ctx.LastPurchaseDate.IsZero() {
		reason = fmt.Sprintf("%s on %s", reason, ctx.LastPurchaseDate.Format("2006-01-02"))
	}
	if recommendation.Product != "" {
		reason = fmt.Sprintf("%s; recommend %s because %s.", reason, recommendation.Product, strings.ToLower(recommendation.Pitch))
	}

	return CustomerActionDecision{
		Action:             action,
		Confidence:         confidence,
		TemplateRequired:   req.LastInteractionAt.IsZero() || time.Since(req.LastInteractionAt) > 24*time.Hour,
		Template:           "device_support_checkin_v1",
		RecommendedProduct: recommendation.Product,
		LastProductBought:  ctx.LastProduct,
		ProductCategory:    ctx.ProductCategory,
		Reason:             reason,
		BotGrade:           botGrade(confidence),
		ZohoCustomerID:     ctx.ZohoCustomerID,
	}
}

func (s *Server) updateAttioRecommendation(req customerActionRequest, decision CustomerActionDecision) error {
	values := map[string]interface{}{
		"recommended_action":         decision.Action,
		"recommended_product":        decision.RecommendedProduct,
		"recommendation_reason":      decision.Reason,
		"recommendation_confidence":  decision.Confidence,
		"bot_grade":                  decision.BotGrade,
		"last_product_bought":        decision.LastProductBought,
		"last_product_category":      decision.ProductCategory,
		"last_recommendation_at":     time.Now().Format(time.RFC3339),
		"whatsapp_template_required": fmt.Sprintf("%t", decision.TemplateRequired),
	}
	if decision.ZohoCustomerID != "" {
		values["zoho_customer_id"] = decision.ZohoCustomerID
	}

	objectSlug := firstNonBlank(req.AttioObject, s.config.CustomerActionObject)
	if req.AttioRecordID != "" {
		return s.attio.UpdateRecord(objectSlug, req.AttioRecordID, values)
	}
	if decision.ZohoCustomerID != "" && objectSlug == "customers" {
		_, err := s.attio.UpsertRecordReturningID("customers", "zoho_customer_id", values)
		return err
	}
	return nil
}

func latestZohoOrder(orders []zoho.SalesOrder) zoho.SalesOrder {
	var latest zoho.SalesOrder
	for _, order := range orders {
		if latest.ID == "" || order.CreatedTime.After(latest.CreatedTime) {
			latest = order
		}
	}
	return latest
}

func firstOrderProduct(order zoho.SalesOrder) string {
	for _, item := range order.LineItems {
		if strings.TrimSpace(item.ProductName) != "" {
			return strings.TrimSpace(item.ProductName)
		}
	}
	return ""
}

func firstRecommendation(productName string) messaging.Recommendation {
	recs := messaging.GetRecommendations(productName)
	if len(recs) == 0 {
		return messaging.Recommendation{}
	}
	return recs[0]
}

func isRiskySegment(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "risk", "risky", "at risk", "at_risk", "lapsed":
		return true
	default:
		return false
	}
}

func botGrade(confidence float64) string {
	switch {
	case confidence >= 0.8:
		return "A"
	case confidence >= 0.6:
		return "B"
	case confidence >= 0.4:
		return "C"
	default:
		return "Hold"
	}
}

func lookupFloat(payload interface{}, keys ...string) float64 {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[normalizeKey(key)] = struct{}{}
	}
	value, ok := findValue(payload, keySet)
	if !ok {
		return 0
	}
	return valueToFloat(value)
}

func lookupTime(payload interface{}, keys ...string) time.Time {
	if value := lookupString(payload, keys...); value != "" {
		return parseFlexibleTime(value)
	}
	return time.Time{}
}

func valueToFloat(value interface{}) float64 {
	switch v := value.(type) {
	case nil:
		return 0
	case float64:
		return v
	case int:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	case string:
		cleaned := strings.ReplaceAll(strings.TrimSpace(v), ",", "")
		f, _ := strconv.ParseFloat(cleaned, 64)
		return f
	case map[string]interface{}:
		for _, key := range []string{"value", "amount", "number", "text"} {
			if f := valueToFloat(v[key]); f != 0 {
				return f
			}
		}
	case []interface{}:
		for _, item := range v {
			if f := valueToFloat(item); f != 0 {
				return f
			}
		}
	}
	return 0
}

func parseFlexibleTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t
		}
	}
	return time.Time{}
}

func roundFloat(value float64, places int) float64 {
	factor := math.Pow(10, float64(places))
	return math.Round(value*factor) / factor
}

func normalizeComparable(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}
