package messaging

import (
	"fmt"
	"strings"
	"time"
)

// CustomerContext holds everything needed to personalize a WhatsApp message.
type CustomerContext struct {
	Name              string
	LastProductBought string
	DaysSincePurchase int
	TotalSpent        float64
	PurchaseCount     int
	CustomerStatus    string // Active, Warm, At Risk, Lapsed
}

// FormatReachoutMessage generates a WhatsApp-friendly message that
// recommends accessories/protection for the customer's last purchase.
func FormatReachoutMessage(ctx CustomerContext) string {
	firstName := strings.Split(ctx.Name, " ")[0]
	recs := GetRecommendations(ctx.LastProductBought)

	// Pick top 3 recommendations for the message.
	if len(recs) > 3 {
		recs = recs[:3]
	}

	switch ctx.CustomerStatus {
	case "Lapsed":
		return formatLapsed(firstName, ctx, recs)
	case "At Risk":
		return formatAtRisk(firstName, ctx, recs)
	default:
		return formatWarm(firstName, ctx, recs)
	}
}

func formatAtRisk(firstName string, ctx CustomerContext, recs []Recommendation) string {
	var recLines strings.Builder
	for i, r := range recs {
		recLines.WriteString(fmt.Sprintf("%d. *%s* — %s\n", i+1, r.Product, r.Pitch))
	}

	return fmt.Sprintf(`Hi %s! 👋

How's your *%s* treating you? We hope you're loving it!

Since you have it, we thought these might be useful:

%s
Would you like pricing or to see pictures of any of these? Just reply with the number (1, 2, or 3).

— Gadget Connect
📞 0719 300 300
🌐 gadgetconnect.co.ke`, firstName, ctx.LastProductBought, recLines.String())
}

func formatLapsed(firstName string, ctx CustomerContext, recs []Recommendation) string {
	var recLines strings.Builder
	for i, r := range recs {
		recLines.WriteString(fmt.Sprintf("%d. *%s* — %s\n", i+1, r.Product, r.Pitch))
	}

	return fmt.Sprintf(`Hey %s! 👋

It's been a minute! We still remember your *%s* — hope it's going strong.

We've got some things that pair great with it:

%s
Interested in any of these? Reply with the number and we'll send you details + pricing.

— Gadget Connect
📞 0719 300 300
🌐 gadgetconnect.co.ke`, firstName, ctx.LastProductBought, recLines.String())
}

func formatWarm(firstName string, ctx CustomerContext, recs []Recommendation) string {
	var recLines strings.Builder
	for i, r := range recs {
		recLines.WriteString(fmt.Sprintf("%d. *%s* — %s\n", i+1, r.Product, r.Pitch))
	}

	return fmt.Sprintf(`Hi %s! 👋

Enjoying your *%s*? Here are some things that go perfectly with it:

%s
Reply with a number to get details + pictures, or say HI if you need help with anything else.

— Gadget Connect
📞 0719 300 300
🌐 gadgetconnect.co.ke`, firstName, ctx.LastProductBought, recLines.String())
}

// FormatBackInStockMessage generates a WhatsApp message for back-in-stock alerts.
func FormatBackInStockMessage(firstName, productName string) string {
	return fmt.Sprintf(`Hi %s! 🎉

Great news — *%s* is back in stock!

Last time it sold out quickly. Want us to reserve one for you?

Reply YES to order, or ASK if you have any questions.

— Gadget Connect
📞 0719 300 300
🌐 gadgetconnect.co.ke`, firstName, productName)
}

// TestPreview generates formatted previews of all message variants.
func TestPreview() string {
	var b strings.Builder

	b.WriteString("═══════════════════════════════════════════════════\n")
	b.WriteString("  WHATSAPP MESSAGE PREVIEWS — Gadget Connect\n")
	b.WriteString(fmt.Sprintf("  Generated: %s\n", time.Now().Format("2006-01-02 15:04")))
	b.WriteString("═══════════════════════════════════════════════════\n\n")

	// Scenario 1: Phone buyer (At Risk)
	phone := CustomerContext{
		Name:              "Brian Mwangi",
		LastProductBought: "Samsung Galaxy S24 Ultra",
		DaysSincePurchase: 75,
		TotalSpent:        185000,
		PurchaseCount:     3,
		CustomerStatus:    "At Risk",
	}
	b.WriteString("┌─── SCENARIO: Phone buyer (At Risk, 75 days) ───┐\n\n")
	b.WriteString(FormatReachoutMessage(phone))
	b.WriteString("\n\n")

	// Scenario 2: Laptop buyer (Lapsed, student context)
	laptop := CustomerContext{
		Name:              "Faith Wanjiku",
		LastProductBought: "MacBook Air M2",
		DaysSincePurchase: 120,
		TotalSpent:        145000,
		PurchaseCount:     1,
		CustomerStatus:    "Lapsed",
	}
	b.WriteString("┌─── SCENARIO: Laptop buyer (Lapsed, 120 days) ──┐\n\n")
	b.WriteString(FormatReachoutMessage(laptop))
	b.WriteString("\n\n")

	// Scenario 3: Smartwatch buyer (Warm)
	watch := CustomerContext{
		Name:              "Kevin Otieno",
		LastProductBought: "Apple Watch Series 9",
		DaysSincePurchase: 40,
		TotalSpent:        65000,
		PurchaseCount:     2,
		CustomerStatus:    "Warm",
	}
	b.WriteString("┌─── SCENARIO: Smartwatch buyer (Warm, 40 days) ──┐\n\n")
	b.WriteString(FormatReachoutMessage(watch))
	b.WriteString("\n\n")

	// Scenario 4: Earbuds buyer (Warm)
	earbuds := CustomerContext{
		Name:              "Amina Hassan",
		LastProductBought: "AirPods Pro 2",
		DaysSincePurchase: 35,
		TotalSpent:        42000,
		PurchaseCount:     2,
		CustomerStatus:    "Warm",
	}
	b.WriteString("┌─── SCENARIO: Earbuds buyer (Warm, 35 days) ─────┐\n\n")
	b.WriteString(FormatReachoutMessage(earbuds))
	b.WriteString("\n\n")

	// Scenario 5: Back in stock
	b.WriteString("┌─── SCENARIO: Back in stock ──────────────────────┐\n\n")
	b.WriteString(FormatBackInStockMessage("Brian", "iPhone 15 Pro Max 256GB"))
	b.WriteString("\n\n")

	b.WriteString("═══════════════════════════════════════════════════\n")
	b.WriteString("  Reply format: customer replies 1/2/3 → next step\n")
	b.WriteString("  sends product image + price + order link\n")
	b.WriteString("═══════════════════════════════════════════════════\n")

	return b.String()
}
