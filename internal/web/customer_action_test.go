package web

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDecideCustomerActionStartsConversationForHighConfidenceCustomer(t *testing.T) {
	decision := decideCustomerAction(customerActionRequest{
		Phone:             "254711000000",
		LTV:               75000,
		CustomerStatus:    "At Risk",
		LastInteractionAt: time.Now().Add(-48 * time.Hour),
	}, customerContext{
		ZohoCustomerID:   "cust_1",
		LastProduct:      "iPhone 13",
		ProductCategory:  "phone",
		TotalSpent:       75000,
		PurchaseCount:    2,
		LastPurchaseDate: time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC),
		HasZohoMatch:     true,
	})

	if decision.Action != "start_whatsapp_conversation" {
		t.Fatalf("action = %q, want start_whatsapp_conversation", decision.Action)
	}
	if decision.RecommendedProduct == "" {
		t.Fatal("recommended product is empty")
	}
	if !decision.TemplateRequired {
		t.Fatal("template should be required outside the 24-hour reply window")
	}
	if decision.BotGrade != "A" {
		t.Fatalf("bot grade = %q, want A", decision.BotGrade)
	}
}

func TestDecideCustomerActionBlocksDoNotContact(t *testing.T) {
	decision := decideCustomerAction(customerActionRequest{
		Phone:        "254711000000",
		DoNotContact: "yes",
	}, customerContext{
		ZohoCustomerID: "cust_1",
		HasZohoMatch:   true,
		LastProduct:    "iPhone 13",
	})

	if decision.Action != "do_nothing" {
		t.Fatalf("action = %q, want do_nothing", decision.Action)
	}
	if decision.Confidence != 0 {
		t.Fatalf("confidence = %.2f, want 0", decision.Confidence)
	}
}

func TestCustomerActionResponseFlattensDecisionFields(t *testing.T) {
	body, err := json.Marshal(customerActionResponse{
		CustomerActionDecision: CustomerActionDecision{
			Action:     "start_whatsapp_conversation",
			Confidence: 0.82,
			Reason:     "reason",
			BotGrade:   "A",
		},
		AttioUpdated: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["action"] != "start_whatsapp_conversation" {
		t.Fatalf("action field missing from response: %s", string(body))
	}
	if payload["attio_updated"] != true {
		t.Fatalf("attio_updated field missing from response: %s", string(body))
	}
}
