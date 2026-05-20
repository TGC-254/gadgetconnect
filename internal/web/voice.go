package web

// voice.go — exchange layer between Attio, Vapi, and the backend.
//
// Flow:
//   Attio workflow  → POST /voice/calls/enqueue    → backend queues call via Vapi API
//   Vapi (during call) → POST /voice/tools/*       → backend returns context / saves data
//   Vapi (call end) → POST /voice/vapi/webhook     → backend updates Attio record + note
//
// Rule: Vapi talks, backend decides, Attio stores.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// ─── Vapi wire types ──────────────────────────────────────────────────────────

// vapiEvent is the top-level body Vapi sends to our server URL.
type vapiEvent struct {
	Message vapiEventMessage `json:"message"`
}

type vapiEventMessage struct {
	Type         string         `json:"type"`
	Call         vapiCall       `json:"call"`
	ToolCallList []vapiToolCall `json:"toolCallList"`
	// end-of-call-report fields
	EndedReason string        `json:"endedReason,omitempty"`
	Transcript  string        `json:"transcript,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	Artifact    *vapiArtifact `json:"artifact,omitempty"`
}

type vapiCall struct {
	ID                 string                 `json:"id"`
	Customer           vapiCustomer           `json:"customer"`
	AssistantOverrides vapiAssistantOverrides `json:"assistantOverrides"`
}

type vapiAssistantOverrides struct {
	VariableValues map[string]interface{} `json:"variableValues"`
}

type vapiCustomer struct {
	Number string `json:"number"`
	Name   string `json:"name"`
}

type vapiToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function vapiToolFunc `json:"function"`
}

type vapiToolFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON-encoded string
}

type vapiArtifact struct {
	Transcript string `json:"transcript,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

type vapiToolResponse struct {
	Results []vapiToolResult `json:"results"`
}

type vapiToolResult struct {
	ToolCallID string `json:"toolCallId"`
	Result     string `json:"result"`
}

// ─── Enqueue call ─────────────────────────────────────────────────────────────

type enqueueCallRequest struct {
	Phone          string `json:"phone"`
	Name           string `json:"name"`
	ZohoCustomerID string `json:"zoho_customer_id"`
	Notes          string `json:"notes"`
}

// handleVoiceEnqueue accepts a customer identifier from an Attio workflow and
// chooses one of three call modes automatically:
//
//   - simulate  — no VAPI_API_KEY: fetches full customer context and writes a
//     "call brief" note to Attio, proving the Attio→backend→Attio pipeline
//     without needing Vapi at all.
//
//   - web_call  — VAPI_API_KEY set but no VAPI_PHONE_NUMBER_ID: creates a Vapi
//     web call session (WebRTC, no phone number or SIP required). Returns a
//     webCallUrl the tester opens in a browser. Vapi calls the tool endpoints
//     during the session, fires end-of-call-report at the end, and the backend
//     writes the summary back to Attio — full flow.
//
//   - phone_call — both VAPI_API_KEY and VAPI_PHONE_NUMBER_ID set: real
//     outbound PSTN call, same flow as above.
//
//     POST /voice/calls/enqueue
func (s *Server) handleVoiceEnqueue(c *gin.Context) {
	if !s.authorizeAdmin(c) {
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var req enqueueCallRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json: " + err.Error()})
		return
	}

	phone := strings.TrimSpace(req.Phone)
	zohoID := strings.TrimSpace(req.ZohoCustomerID)
	if phone == "" && zohoID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone or zoho_customer_id is required"})
		return
	}

	// Always look up the customer so every mode has real data.
	var rec map[string]interface{}
	if zohoID != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "zoho_customer_id", zohoID)
	}
	if rec == nil && phone != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "phone", phone)
	}

	// Fill phone/name from Attio when not supplied in the request.
	name := strings.TrimSpace(req.Name)
	if rec != nil {
		if phone == "" {
			phone = attioStringValue(rec, "phone")
		}
		if name == "" {
			name = attioStringValue(rec, "name")
		}
	}
	if name == "" {
		name = "Customer"
	}

	// Pre-fetch the full customer context from Attio so Vapi has it from the
	// very first word of the call — injected via assistantOverrides.variableValues.
	// The tools are then used for mid-call lookups (stock, saving info) not
	// for bootstrapping who the customer is.
	vars := s.buildCallVariables(c.Request.Context(), phone, zohoID, rec)

	// ── Mode selection ────────────────────────────────────────────────────────
	if s.config.VapiAPIKey == "" {
		// Mode: simulate — no Vapi at all.
		result := s.simulateCall(c.Request.Context(), phone, zohoID, name, rec, req.Notes)
		c.JSON(http.StatusOK, result)
		return
	}

	if s.config.VapiPhoneNumberID == "" {
		// Mode: web call — Vapi key present but no phone number yet.
		callID, webCallURL, err := s.createVapiWebCall(c.Request.Context(), vars)
		if err != nil {
			log.Printf("vapi web call failed for %s: %v", phone, err)
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		log.Printf("Vapi web call created: id=%s url=%s name=%s", callID, webCallURL, name)
		c.JSON(http.StatusAccepted, gin.H{
			"mode":          "web_call",
			"call_id":       callID,
			"web_call_url":  webCallURL,
			"name":          name,
			"phone":         phone,
			"customer_vars": vars,
			"instructions":  "Open web_call_url in a browser to answer the call. Customer context is pre-loaded in the assistant.",
		})
		return
	}

	// Mode: phone call — full PSTN outbound.
	if phone == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone is required for an outbound phone call"})
		return
	}
	callID, err := s.createVapiPhoneCall(c.Request.Context(), phone, name, vars)
	if err != nil {
		log.Printf("vapi phone call failed phone=%s: %v", phone, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	log.Printf("Vapi phone call enqueued: id=%s phone=%s name=%s", callID, phone, name)
	c.JSON(http.StatusAccepted, gin.H{
		"mode":    "phone_call",
		"call_id": callID,
		"phone":   phone,
		"name":    name,
	})
}

// simulateCall runs the full context-gathering pipeline without Vapi and writes
// a "call brief" note to Attio, proving the entire Attio→backend→Attio path.
func (s *Server) simulateCall(ctx context.Context, phone, zohoID, name string, rec map[string]interface{}, extraNotes string) map[string]interface{} {
	args := map[string]interface{}{}
	if zohoID != "" {
		args["zoho_customer_id"] = zohoID
	}
	contextJSON := s.toolCustomerContext(ctx, phone, args)
	recommendJSON := s.toolRecommendProduct(ctx, phone, args)

	// Parse context back so we can include key fields in the note.
	var ctx2 map[string]interface{}
	_ = json.Unmarshal([]byte(contextJSON), &ctx2)
	var rec2 map[string]interface{}
	_ = json.Unmarshal([]byte(recommendJSON), &rec2)

	noteContent := buildSimulatedCallNote(name, phone, ctx2, rec2, extraNotes)

	var attioNoteErr string
	if rec != nil {
		recordID := attioRecordID(rec)
		if recordID != "" {
			if err := s.attio.CreateNote(s.config.CustomerActionObject, recordID, "Simulated call brief", noteContent); err != nil {
				log.Printf("simulateCall: create note for %s: %v", recordID, err)
				attioNoteErr = err.Error()
			} else {
				log.Printf("simulateCall: note created for record %s (%s)", recordID, name)
			}
		}
	}

	result := map[string]interface{}{
		"mode":               "simulate",
		"name":               name,
		"phone":              phone,
		"customer_context":   ctx2,
		"recommendation":     rec2,
		"attio_note_written": attioNoteErr == "",
	}
	if attioNoteErr != "" {
		result["attio_note_error"] = attioNoteErr
	}
	return result
}

// buildCallVariables fetches rich customer context from Attio and returns it as
// a flat string map suitable for Vapi's assistantOverrides.variableValues.
// The assistant's system prompt can reference these as {{customer_name}} etc.
func (s *Server) buildCallVariables(ctx context.Context, phone, zohoID string, rec map[string]interface{}) map[string]interface{} {
	vars := map[string]interface{}{}

	if rec == nil {
		vars["customer_found"] = "false"
		return vars
	}

	vars["customer_found"] = "true"
	vars["customer_name"] = attioStringValue(rec, "name")
	vars["customer_phone"] = phone
	vars["customer_email"] = attioStringValue(rec, "email")
	vars["customer_status"] = attioStringValue(rec, "customer_status")
	vars["last_product_bought"] = attioStringValue(rec, "last_product_bought")
	vars["all_products_bought"] = attioStringValue(rec, "all_products_bought")
	vars["top_products_bought"] = attioStringValue(rec, "top_products_bought")
	vars["recent_products_bought"] = attioStringValue(rec, "recent_products_bought")
	vars["distinct_products_bought"] = attioStringValue(rec, "distinct_products_bought")
	vars["units_bought"] = attioStringValue(rec, "units_bought")
	vars["total_spent"] = attioStringValue(rec, "total_spent")
	vars["purchase_count"] = attioStringValue(rec, "purchase_count")
	vars["average_order_value"] = attioStringValue(rec, "average_order_value")
	vars["last_purchase_date"] = attioStringValue(rec, "last_purchase_date")
	vars["days_since_last_purchase"] = attioStringValue(rec, "days_since_last_purchase")
	vars["call_guidance"] = callGuidanceForStatus(attioStringValue(rec, "customer_status"))
	vars["zoho_customer_id"] = zohoID
	vars["attio_record_id"] = attioRecordID(rec)

	// Live stock check on last product.
	lastProductZohoID := attioStringValue(rec, "last_product_zoho_id")
	if lastProductZohoID != "" {
		if qty, err := s.store.GetProductStock(lastProductZohoID); err == nil {
			switch {
			case qty == 0:
				vars["last_product_stock"] = "out of stock"
			case qty <= 5:
				vars["last_product_stock"] = fmt.Sprintf("low stock (%d units)", qty)
			default:
				vars["last_product_stock"] = fmt.Sprintf("in stock (%d units)", qty)
			}
		}
	}

	return vars
}

// createVapiWebCall creates a Vapi web call session (WebRTC, no phone number).
// Returns the call ID and the webCallUrl the tester opens in a browser.
func (s *Server) createVapiWebCall(ctx context.Context, vars map[string]interface{}) (callID, webCallURL string, err error) {
	payload := map[string]interface{}{}
	if s.config.VapiAssistantID != "" {
		payload["assistantId"] = s.config.VapiAssistantID
	}
	assistantOverrides := map[string]interface{}{
		"customerJoinTimeoutSeconds": s.config.VapiCustomerJoinTimeoutSeconds,
	}
	if len(vars) > 0 {
		assistantOverrides["variableValues"] = vars
	}
	payload["assistantOverrides"] = assistantOverrides

	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.vapi.ai/call/web", bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.config.VapiAPIKey)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("vapi web call: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("vapi %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		ID         string `json:"id"`
		WebCallURL string `json:"webCallUrl"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", "", fmt.Errorf("parsing vapi web call response: %w", err)
	}
	return result.ID, result.WebCallURL, nil
}

// createVapiPhoneCall POSTs to Vapi's /call/phone endpoint for real PSTN calls.
func (s *Server) createVapiPhoneCall(ctx context.Context, phone, name string, vars map[string]interface{}) (string, error) {
	payload := map[string]interface{}{
		"phoneNumberId": s.config.VapiPhoneNumberID,
		"customer": map[string]interface{}{
			"number": phone,
			"name":   name,
		},
	}
	if s.config.VapiAssistantID != "" {
		payload["assistantId"] = s.config.VapiAssistantID
	}
	if len(vars) > 0 {
		payload["assistantOverrides"] = map[string]interface{}{
			"variableValues": vars,
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.vapi.ai/call/phone", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.config.VapiAPIKey)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("vapi phone call: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("vapi %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("parsing vapi phone call response: %w", err)
	}
	return result.ID, nil
}

// handleVoiceSimulate is a dedicated endpoint for dry-run testing the full
// Attio→backend→Attio pipeline without needing Vapi or a phone number.
// Identical to enqueue's simulate mode but always runs regardless of config.
//
//	POST /voice/calls/simulate
func (s *Server) handleVoiceSimulate(c *gin.Context) {
	if !s.authorizeAdmin(c) {
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	var req enqueueCallRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json: " + err.Error()})
		return
	}

	phone := strings.TrimSpace(req.Phone)
	zohoID := strings.TrimSpace(req.ZohoCustomerID)
	if phone == "" && zohoID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone or zoho_customer_id is required"})
		return
	}

	var rec map[string]interface{}
	if zohoID != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "zoho_customer_id", zohoID)
	}
	if rec == nil && phone != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "phone", phone)
	}

	name := strings.TrimSpace(req.Name)
	if rec != nil {
		if phone == "" {
			phone = attioStringValue(rec, "phone")
		}
		if name == "" {
			name = attioStringValue(rec, "name")
		}
	}
	if name == "" {
		name = "Customer"
	}

	result := s.simulateCall(c.Request.Context(), phone, zohoID, name, rec, req.Notes)
	c.JSON(http.StatusOK, result)
}

// ─── Vapi webhook ─────────────────────────────────────────────────────────────

// handleVapiWebhook receives all Vapi call events.
// It dispatches tool-call messages to internal tool handlers and writes
// call-ended summaries back to Attio.
//
//	POST /voice/vapi/webhook
func (s *Server) handleVapiWebhook(c *gin.Context) {
	if !s.authorizeVapiWebhook(c) {
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 2<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	var event vapiEvent
	if err := json.Unmarshal(body, &event); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json: " + err.Error()})
		return
	}

	msg := event.Message
	log.Printf("Vapi webhook: type=%s call_id=%s phone=%s", msg.Type, msg.Call.ID, msg.Call.Customer.Number)

	switch msg.Type {
	case "tool-calls":
		results := s.dispatchToolCalls(c.Request.Context(), msg.Call, msg.ToolCallList)
		c.JSON(http.StatusOK, vapiToolResponse{Results: results})

	case "end-of-call-report":
		// Write back to Attio in the background so Vapi gets a fast 200.
		go s.handleCallEnded(msg)
		c.JSON(http.StatusOK, gin.H{"status": "received"})

	default:
		// status-update, speech-update, etc. — acknowledge and ignore.
		c.JSON(http.StatusOK, gin.H{"status": "ignored", "type": msg.Type})
	}
}

// dispatchToolCalls routes each tool call in a Vapi tool-calls event to the
// appropriate internal handler and returns the results slice.
func (s *Server) dispatchToolCalls(ctx context.Context, call vapiCall, toolCalls []vapiToolCall) []vapiToolResult {
	// For web calls, call.Customer.Number is always empty. Seed phone and
	// zoho_customer_id from the variableValues injected at call creation time
	// so tool handlers can still find the customer.
	phone := call.Customer.Number
	vars := call.AssistantOverrides.VariableValues
	if phone == "" {
		if v, _ := vars["customer_phone"].(string); v != "" {
			phone = v
		}
	}
	baseZohoID, _ := vars["zoho_customer_id"].(string)
	baseRecordID, _ := vars["attio_record_id"].(string)

	results := make([]vapiToolResult, 0, len(toolCalls))
	for _, tc := range toolCalls {
		var args map[string]interface{}
		_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
		if args == nil {
			args = map[string]interface{}{}
		}
		// Inject fallback identifiers so tool impls don't need to know about
		// web-call vs phone-call differences.
		if phone != "" {
			if _, ok := args["phone"]; !ok {
				args["phone"] = phone
			}
		}
		if baseZohoID != "" {
			if _, ok := args["zoho_customer_id"]; !ok {
				args["zoho_customer_id"] = baseZohoID
			}
		}
		if baseRecordID != "" {
			if _, ok := args["attio_record_id"]; !ok {
				args["attio_record_id"] = baseRecordID
			}
		}

		var result string
		switch tc.Function.Name {
		case "get_customer_context", "customer_context":
			result = s.toolCustomerContext(ctx, phone, args)
		case "save_customer_info", "save_info":
			result = s.toolSaveCustomerInfo(ctx, phone, args)
		case "recommend_product", "get_recommendation":
			result = s.toolRecommendProduct(ctx, phone, args)
		default:
			result = fmt.Sprintf(`{"error":"unknown tool %q"}`, tc.Function.Name)
		}

		results = append(results, vapiToolResult{ToolCallID: tc.ID, Result: result})
	}
	return results
}

// handleCallEnded writes the call outcome back to Attio as a note.
func (s *Server) handleCallEnded(msg vapiEventMessage) {
	phone := msg.Call.Customer.Number
	vars := msg.Call.AssistantOverrides.VariableValues

	// Log the ended reason immediately for debugging.
	log.Printf("Call ended: call_id=%s reason=%s duration=~19s", msg.Call.ID, msg.EndedReason)

	// Web calls never have a customer phone number. Fall back to identifiers
	// that were injected into variableValues when the call was created.
	if phone == "" {
		if v, _ := vars["customer_phone"].(string); v != "" {
			phone = v
		}
	}

	transcript := msg.Transcript
	summary := msg.Summary
	if msg.Artifact != nil {
		if msg.Artifact.Transcript != "" {
			transcript = msg.Artifact.Transcript
		}
		if msg.Artifact.Summary != "" {
			summary = msg.Artifact.Summary
		}
	}

	// Fast path: if attio_record_id is in variableValues we can skip the
	// CRM lookup entirely.
	var recordID string
	if v, _ := vars["attio_record_id"].(string); v != "" {
		recordID = v
		log.Printf("handleCallEnded: using attio_record_id=%s from variableValues (call_id=%s)", recordID, msg.Call.ID)
	}

	if recordID == "" {
		// Slow path: look up by zoho_customer_id or phone.
		var rec map[string]interface{}
		var err error
		if zohoID, _ := vars["zoho_customer_id"].(string); zohoID != "" {
			rec, err = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "zoho_customer_id", zohoID)
			if err != nil {
				log.Printf("handleCallEnded: lookup by zoho_customer_id %s: %v", zohoID, err)
			}
		}
		if rec == nil && phone != "" {
			rec, err = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "phone", phone)
			if err != nil {
				log.Printf("handleCallEnded: lookup by phone %s: %v", phone, err)
			}
		}
		if rec == nil {
			log.Printf("handleCallEnded: customer not found (phone=%q, call_id=%s) — skipping Attio update", phone, msg.Call.ID)
			return
		}
		recordID = attioRecordID(rec)
		if recordID == "" {
			log.Printf("handleCallEnded: missing record_id for phone %s", phone)
			return
		}
	}

	noteContent := buildCallNoteContent(msg.EndedReason, summary, transcript)
	if err := s.attio.CreateNote(s.config.CustomerActionObject, recordID, "Voice call summary", noteContent); err != nil {
		log.Printf("handleCallEnded: create note for record %s: %v", recordID, err)
	}
}

// ─── Tool endpoints (called directly by Vapi per-tool server.url) ─────────────

// handleVoiceToolCustomerContext returns rich customer context to Vapi.
//
//	POST /voice/tools/customer-context
func (s *Server) handleVoiceToolCustomerContext(c *gin.Context) {
	if !s.authorizeVapiWebhook(c) {
		return
	}
	phone, args, toolCallID, err := parseToolRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	result := s.toolCustomerContext(c.Request.Context(), phone, args)
	c.JSON(http.StatusOK, vapiToolResponse{
		Results: []vapiToolResult{{ToolCallID: toolCallID, Result: result}},
	})
}

// handleVoiceToolSaveCustomerInfo persists data collected during a call.
//
//	POST /voice/tools/save-customer-info
func (s *Server) handleVoiceToolSaveCustomerInfo(c *gin.Context) {
	if !s.authorizeVapiWebhook(c) {
		return
	}
	phone, args, toolCallID, err := parseToolRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	result := s.toolSaveCustomerInfo(c.Request.Context(), phone, args)
	c.JSON(http.StatusOK, vapiToolResponse{
		Results: []vapiToolResult{{ToolCallID: toolCallID, Result: result}},
	})
}

// handleVoiceToolRecommendProduct returns a product recommendation with stock status.
//
//	POST /voice/tools/recommend-product
func (s *Server) handleVoiceToolRecommendProduct(c *gin.Context) {
	if !s.authorizeVapiWebhook(c) {
		return
	}
	phone, args, toolCallID, err := parseToolRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	result := s.toolRecommendProduct(c.Request.Context(), phone, args)
	c.JSON(http.StatusOK, vapiToolResponse{
		Results: []vapiToolResult{{ToolCallID: toolCallID, Result: result}},
	})
}

// ─── Tool implementations ─────────────────────────────────────────────────────

// toolCustomerContext looks up the customer in Attio and returns a JSON string
// containing everything Vapi needs to conduct an intelligent call:
// name, phone, status, purchase history, stock signal, and call guidance.
func (s *Server) toolCustomerContext(ctx context.Context, phone string, args map[string]interface{}) string {
	if v, _ := args["phone"].(string); v != "" {
		phone = v
	}
	zohoID, _ := args["zoho_customer_id"].(string)

	var rec map[string]interface{}
	if zohoID != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "zoho_customer_id", zohoID)
	}
	if rec == nil && phone != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "phone", phone)
	}
	if rec == nil {
		return `{"found":false,"message":"Customer not found in CRM. Collect their details during this call."}`
	}

	name := attioStringValue(rec, "name")
	status := attioStringValue(rec, "customer_status")
	lastProduct := attioStringValue(rec, "last_product_bought")
	allProducts := attioStringValue(rec, "all_products_bought")
	topProducts := attioStringValue(rec, "top_products_bought")
	recentProducts := attioStringValue(rec, "recent_products_bought")
	totalSpent := attioStringValue(rec, "total_spent")
	purchaseCount := attioStringValue(rec, "purchase_count")
	distinctProducts := attioStringValue(rec, "distinct_products_bought")
	unitsBought := attioStringValue(rec, "units_bought")
	avgOrder := attioStringValue(rec, "average_order_value")
	lastPurchaseDate := attioStringValue(rec, "last_purchase_date")
	daysSince := attioStringValue(rec, "days_since_last_purchase")
	email := attioStringValue(rec, "email")
	lastProductZohoID := attioStringValue(rec, "last_product_zoho_id")

	// Check live stock for the customer's last product.
	lastProductStock := "unknown"
	if lastProductZohoID != "" {
		qty, err := s.store.GetProductStock(lastProductZohoID)
		if err == nil {
			switch {
			case qty == 0:
				lastProductStock = "out of stock"
			case qty <= 5:
				lastProductStock = fmt.Sprintf("low stock (%d units)", qty)
			default:
				lastProductStock = fmt.Sprintf("in stock (%d units)", qty)
			}
		}
	}

	out, _ := json.Marshal(map[string]interface{}{
		"found":     true,
		"record_id": attioRecordID(rec),
		"name":      name,
		"phone":     phone,
		"email":     email,
		"status":    status,
		// Purchase summary — the key data for upsell conversations
		"last_product_bought":      lastProduct,
		"last_product_stock":       lastProductStock,
		"all_products_bought":      allProducts,
		"top_products_bought":      topProducts,
		"recent_products_bought":   recentProducts,
		"distinct_products_bought": distinctProducts,
		"units_bought":             unitsBought,
		"total_spent":              totalSpent,
		"purchase_count":           purchaseCount,
		"average_order_value":      avgOrder,
		"last_purchase_date":       lastPurchaseDate,
		"days_since_last_purchase": daysSince,
		"call_guidance":            callGuidanceForStatus(status),
	})
	return string(out)
}

// toolSaveCustomerInfo validates and writes data collected during the call to Attio.
// Vapi must never write directly — all writes go through this function.
func (s *Server) toolSaveCustomerInfo(ctx context.Context, phone string, args map[string]interface{}) string {
	if v, _ := args["phone"].(string); v != "" {
		phone = v
	}
	zohoID, _ := args["zoho_customer_id"].(string)

	var rec map[string]interface{}
	if zohoID != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "zoho_customer_id", zohoID)
	}
	if rec == nil && phone != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "phone", phone)
	}
	if rec == nil {
		return `{"success":false,"message":"Customer not found — cannot save info"}`
	}

	recordID := attioRecordID(rec)
	if recordID == "" {
		return `{"success":false,"message":"Record ID missing"}`
	}

	// Allowlist: only fields we explicitly support updating via voice.
	// This prevents Vapi from accidentally overwriting core sync fields.
	allowed := []string{
		"preferred_phone",
		"preferred_email",
		"current_device",
		"budget_range",
		"product_interest",
		"preferred_contact_time",
		"whatsapp_opt_in",
		"reason_stopped_buying",
		"next_purchase_timeline",
		"call_notes",
	}
	update := make(map[string]interface{}, len(allowed))
	for _, field := range allowed {
		if val, ok := args[field]; ok {
			update[field] = val
		}
	}

	if len(update) == 0 {
		return `{"success":false,"message":"No recognised fields provided to save"}`
	}

	if err := s.attio.UpdateRecord(s.config.CustomerActionObject, recordID, update); err != nil {
		log.Printf("toolSaveCustomerInfo: update record %s: %v", recordID, err)
		return fmt.Sprintf(`{"success":false,"message":"Failed to save: %s"}`, err.Error())
	}

	// Return sorted list of saved field names for clarity.
	saved := make([]string, 0, len(update))
	for k := range update {
		saved = append(saved, k)
	}
	sort.Strings(saved)
	out, _ := json.Marshal(map[string]interface{}{
		"success": true,
		"saved":   saved,
		"message": fmt.Sprintf("Saved %d field(s) to CRM", len(saved)),
	})
	return string(out)
}

// toolRecommendProduct returns a product recommendation with live stock status.
func (s *Server) toolRecommendProduct(ctx context.Context, phone string, args map[string]interface{}) string {
	if v, _ := args["phone"].(string); v != "" {
		phone = v
	}
	zohoID, _ := args["zoho_customer_id"].(string)

	var rec map[string]interface{}
	if zohoID != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "zoho_customer_id", zohoID)
	}
	if rec == nil && phone != "" {
		rec, _ = s.attio.FindRecordByAttribute(s.config.CustomerActionObject, "phone", phone)
	}

	budget, _ := args["budget_range"].(string)
	category, _ := args["category"].(string)

	var lastProduct, lastProductZohoID, status string
	if rec != nil {
		lastProduct = attioStringValue(rec, "last_product_bought")
		lastProductZohoID = attioStringValue(rec, "last_product_zoho_id")
		status = attioStringValue(rec, "customer_status")
	}

	lastProductInStock := false
	lastProductQty := -1
	if lastProductZohoID != "" {
		if qty, err := s.store.GetProductStock(lastProductZohoID); err == nil && qty >= 0 {
			lastProductInStock = qty > 0
			lastProductQty = qty
		}
	}

	out, _ := json.Marshal(buildProductRecommendation(
		lastProduct, status, lastProductInStock, lastProductQty, budget, category,
	))
	return string(out)
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// parseToolRequest parses a Vapi tool-call envelope OR a plain JSON body.
// Returns the caller's phone, the tool arguments, and the tool-call ID.
func parseToolRequest(c *gin.Context) (phone string, args map[string]interface{}, toolCallID string, err error) {
	body, readErr := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if readErr != nil {
		return "", nil, "", readErr
	}

	// Try the full Vapi envelope first.
	var event vapiEvent
	if jsonErr := json.Unmarshal(body, &event); jsonErr == nil && len(event.Message.ToolCallList) > 0 {
		tc := event.Message.ToolCallList[0]
		toolCallID = tc.ID
		phone = event.Message.Call.Customer.Number
		if jsonErr2 := json.Unmarshal([]byte(tc.Function.Arguments), &args); jsonErr2 != nil || args == nil {
			args = map[string]interface{}{}
		}
		return phone, args, toolCallID, nil
	}

	// Fall back to a plain JSON map (useful for direct testing).
	if jsonErr := json.Unmarshal(body, &args); jsonErr != nil {
		return "", nil, "", fmt.Errorf("invalid json: %w", jsonErr)
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	if v, _ := args["phone"].(string); v != "" {
		phone = v
	}
	return phone, args, "", nil
}

// authorizeVapiWebhook validates the VAPI_WEBHOOK_SECRET Bearer token.
// If the secret is not configured, all requests are allowed through.
func (s *Server) authorizeVapiWebhook(c *gin.Context) bool {
	if s.config.VapiWebhookSecret == "" {
		return true
	}
	if bearerToken(c) == s.config.VapiWebhookSecret {
		return true
	}
	c.JSON(http.StatusUnauthorized, gin.H{"error": "vapi webhook secret required"})
	return false
}

// attioStringValue extracts a plain string from an Attio record value map.
//
// Attio returns attribute values as:
//
//	{"values": {"field_slug": [{"value": "..."}]}}
func attioStringValue(rec map[string]interface{}, key string) string {
	values, ok := rec["values"].(map[string]interface{})
	if !ok {
		return ""
	}
	field, ok := values[key]
	if !ok {
		return ""
	}
	items, ok := field.([]interface{})
	if !ok || len(items) == 0 {
		return ""
	}
	item, ok := items[0].(map[string]interface{})
	if !ok {
		return ""
	}
	for _, vk := range []string{"value", "original_phone_number", "email_address", "full_name", "first_name", "last_name"} {
		if v, ok := item[vk]; ok && v != nil {
			return strings.TrimSpace(fmt.Sprintf("%v", v))
		}
	}
	return ""
}

// callGuidanceForStatus returns agent-facing guidance based on the customer segment.
func callGuidanceForStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active":
		return "Customer is active. Ask about their current device. Upsell accessories or complementary products. Do not offer discounts upfront."
	case "warm":
		return "Customer bought recently. Check satisfaction with last purchase. Introduce new arrivals in the same category."
	case "at risk":
		return "Customer is at risk of churning. Ask what would bring them back. Explore availability of products they may need."
	case "lapsed":
		return "Customer has not bought in over 90 days. Ask why they stopped. Understand budget and current device. Give them a concrete reason to return."
	case "high-value", "high value":
		return "High-value customer — treat as VIP. Lead with relationship, not pitch. Do not discount too early."
	default:
		return "New or unknown customer. Introduce yourself, discover their current device, budget, product interest, and preferred contact time."
	}
}

// buildProductRecommendation assembles the recommendation payload for the voice agent.
func buildProductRecommendation(lastProduct, status string, lastInStock bool, lastQty int, budget, category string) map[string]interface{} {
	rec := map[string]interface{}{
		"last_product":          lastProduct,
		"last_product_in_stock": lastInStock,
	}
	if lastQty >= 0 {
		rec["last_product_qty"] = lastQty
	}

	var suggestion, reason string
	switch {
	case lastProduct != "" && lastInStock:
		suggestion = lastProduct
		reason = "Customer previously purchased this product and it is currently in stock."
	case strings.EqualFold(status, "lapsed") || strings.EqualFold(status, "at risk"):
		suggestion = "Lead with need discovery: ask what they are using now and what they need next before recommending."
		reason = "Customer is lapsed or at risk — discovery before pitch."
	case budget != "":
		cat := firstNonBlank(category, "electronics")
		suggestion = fmt.Sprintf("Find a product in the %s category that fits a %s budget.", cat, budget)
		reason = "Budget-guided recommendation."
	default:
		suggestion = "Ask about their current device and use case to identify the right product."
		reason = "Insufficient context — use discovery questions first."
	}

	rec["suggestion"] = suggestion
	rec["reason"] = reason
	return rec
}

// buildCallNoteContent formats a call note for Attio.
// buildSimulatedCallNote produces an Attio note that proves the pipeline ran
// end-to-end during a simulate-mode test (no Vapi involved).
func buildSimulatedCallNote(name, phone string, ctx2, rec2 map[string]interface{}, extraNotes string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Simulated call brief — %s\n\n", time.Now().Format("2006-01-02 15:04 MST")))
	b.WriteString(fmt.Sprintf("Customer: %s (%s)\n", name, phone))

	if ctx2 != nil {
		writeNoteField(&b, "Status", ctx2["status"])
		writeNoteField(&b, "Last product bought", ctx2["last_product_bought"])
		writeNoteField(&b, "Last product stock", ctx2["last_product_stock"])
		writeNoteField(&b, "All products bought", ctx2["all_products_bought"])
		writeNoteField(&b, "Top products bought", ctx2["top_products_bought"])
		writeNoteField(&b, "Recent products bought", ctx2["recent_products_bought"])
		writeNoteField(&b, "Distinct products", ctx2["distinct_products_bought"])
		writeNoteField(&b, "Units bought", ctx2["units_bought"])
		writeNoteField(&b, "Total spent", ctx2["total_spent"])
		writeNoteField(&b, "Purchase count", ctx2["purchase_count"])
		writeNoteField(&b, "Days since last purchase", ctx2["days_since_last_purchase"])
		if guidance, ok := ctx2["call_guidance"].(string); ok && guidance != "" {
			b.WriteString(fmt.Sprintf("\nCall guidance:\n%s\n", guidance))
		}
	}

	if rec2 != nil {
		b.WriteString("\nRecommendation:\n")
		writeNoteField(&b, "Suggestion", rec2["suggestion"])
		writeNoteField(&b, "Reason", rec2["reason"])
	}

	if extraNotes != "" {
		b.WriteString(fmt.Sprintf("\nNotes from trigger:\n%s\n", extraNotes))
	}

	b.WriteString("\n[This note was created by a simulate-mode test. No call was placed.]")
	return b.String()
}

func writeNoteField(b *strings.Builder, label string, value interface{}) {
	if value == nil {
		return
	}
	s := strings.TrimSpace(fmt.Sprintf("%v", value))
	if s == "" || s == "<nil>" {
		return
	}
	b.WriteString(fmt.Sprintf("  %s: %s\n", label, s))
}

func buildCallNoteContent(endedReason, summary, transcript string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Ended: %s\n", endedReason))
	if summary != "" {
		b.WriteString("\nSummary:\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}
	if transcript != "" {
		const maxLen = 4000
		if len(transcript) > maxLen {
			transcript = transcript[:maxLen] + "\n... [truncated]"
		}
		b.WriteString("\nTranscript:\n")
		b.WriteString(transcript)
	}
	return b.String()
}
