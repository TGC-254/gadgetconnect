package whatsapp

import (
	"strings"
	"testing"

	"gadgetconnect/internal/attio"
)

func TestMessageBuilderWorkflowMessages(t *testing.T) {
	builder := NewMessageBuilder()
	customer := attio.Customer{Name: "Brian Mwangi"}

	if got := builder.WorkflowMessage("risk_customer_recovery", customer).Body; !strings.Contains(got, "checking in from Gadget Connect") {
		t.Fatalf("Risky message = %q", got)
	}
	if got := builder.WorkflowMessage("lapsed_customer_reactivation", customer).Body; !strings.Contains(got, "it's been a while") {
		t.Fatalf("Lapsed message = %q", got)
	}
	if got := builder.WorkflowMessage("new_customer_welcome", customer).Body; !strings.Contains(got, "welcome to Gadget Connect") {
		t.Fatalf("New message = %q", got)
	}
}

func TestMessageBuilderActiveUpsellWithProductName(t *testing.T) {
	builder := NewMessageBuilder()
	got := builder.WorkflowMessage("active_customer_upsell", attio.Customer{
		Name:                 "Brian",
		LastProductPurchased: "iPhone 13",
	}).Body

	if !strings.Contains(got, "thanks for buying the iPhone 13") {
		t.Fatalf("Active upsell message = %q", got)
	}
}
