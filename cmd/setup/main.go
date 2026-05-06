// Command setup provisions the Attio workspace with the customer object,
// all required attributes, and the lists that drive workflow/sequence enrollment.
// Run this once before starting the sync service.
//
// Usage: ATTIO_API_KEY=... go run ./cmd/setup
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

const apiBase = "https://api.attio.com/v2"

var client = &http.Client{Timeout: 30 * time.Second}
var apiKey string

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	apiKey = os.Getenv("ATTIO_API_KEY")
	if apiKey == "" {
		log.Fatal("ATTIO_API_KEY is required")
	}

	// 1. Create the objects.
	fmt.Println("=== Creating 'customers' object ===")
	createObject("customers", "Customer", "Customers")
	fmt.Println("\n=== Creating 'products' object ===")
	createObject("products", "Product", "Products")
	fmt.Println("\n=== Creating 'customer_purchases' object ===")
	createObject("customer_purchases", "Customer Purchase", "Customer Purchases")

	// 2. Create attributes on the products object.
	fmt.Println("\n=== Creating product attributes ===")
	productAttrs := []attribute{
		{Title: "Zoho Product ID", Slug: "zoho_product_id", Type: "text", Unique: true, Required: true},
		{Title: "Name", Slug: "name", Type: "text", Required: true},
		{Title: "Title", Slug: "title", Type: "text"},
		{Title: "Model", Slug: "model", Type: "text", Required: true},
		{Title: "Category", Slug: "category", Type: "select", Required: true},
		{Title: "Brand", Slug: "brand", Type: "select", Required: true},
		{Title: "IMEI / Serial Number", Slug: "imei_serial_number", Type: "text", Unique: true, Required: true},
		{Title: "SKU", Slug: "sku", Type: "text"},
		{Title: "Status", Slug: "status", Type: "text"},
		{Title: "Price", Slug: "price", Type: "currency", Required: true, Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Rate", Slug: "rate", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Price", Slug: "price_4", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Stock", Slug: "stock", Type: "number", Required: true},
		{Title: "Stock", Slug: "stock_2", Type: "number", Required: true},
		{Title: "Stock On Hand", Slug: "stock_on_hand", Type: "number"},
		{Title: "Units Sold", Slug: "units_sold", Type: "number"},
		{Title: "Sales Count", Slug: "sales_count", Type: "number"},
		{Title: "Sales Revenue", Slug: "sales_revenue", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
	}
	for _, a := range productAttrs {
		createAttribute("objects", "products", a)
	}
	for _, option := range []string{
		"Accessories", "Audio", "Components & Repair", "Computers", "Gaming",
		"Home & Office", "Networking", "Other", "Perfume", "Phones",
		"Power & Chargers", "Smartwatches", "Tablets", "TV & Display",
	} {
		createSelectOption("products", "category", option)
	}
	for _, option := range []string{
		"Acer", "Amazon", "Amazfit", "Anker", "Apple", "Asus", "Canon",
		"Dell", "Epson", "Generic", "Google", "Hisense", "HP", "Huawei",
		"Infinix", "JBL", "Lenovo", "LG", "Logitech", "Microsoft", "Motorola",
		"Nokia", "OnePlus", "Oppo", "Realme", "Samsung", "Sony", "TCL",
		"Tecno", "Xiaomi",
	} {
		createSelectOption("products", "brand", option)
	}

	// 3. Create attributes on the customers object.
	fmt.Println("\n=== Creating customer attributes ===")
	customerAttrs := []attribute{
		{Title: "Zoho Customer ID", Slug: "zoho_customer_id", Type: "text", Unique: true, Required: true},
		{Title: "Name", Slug: "name", Type: "text", Required: true},
		{Title: "Email", Slug: "email", Type: "text"},
		{Title: "Phone", Slug: "phone", Type: "text"},
		{Title: "WhatsApp Number", Slug: "whatsapp_number", Type: "text"},
		{Title: "WhatsApp Opt-in", Slug: "whatsapp_opt_in", Type: "select"},
		{Title: "Last Purchase Date", Slug: "last_purchase_date", Type: "date"},
		{Title: "Last WhatsApp Interaction Date", Slug: "last_whatsapp_interaction_date", Type: "date"},
		{Title: "Days Since Last Purchase", Slug: "days_since_last_purchase", Type: "number"},
		{Title: "Purchase Count", Slug: "purchase_count", Type: "number"},
		{Title: "Invoice Count", Slug: "invoice_count", Type: "number"},
		{Title: "Product Line Item Count", Slug: "product_line_item_count", Type: "number"},
		{Title: "Distinct Products Bought", Slug: "distinct_products_bought", Type: "number"},
		{Title: "Units Bought", Slug: "units_bought", Type: "number"},
		{Title: "All Products Bought", Slug: "all_products_bought", Type: "text"},
		{Title: "Top Products Bought", Slug: "top_products_bought", Type: "text"},
		{Title: "Recent Products Bought", Slug: "recent_products_bought", Type: "text"},
		{Title: "Total Spent", Slug: "total_spent", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Average Order Value", Slug: "average_order_value", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Customer Status", Slug: "customer_status", Type: "select"},
		{Title: "Product Interest", Slug: "product_interest", Type: "text"},
		{Title: "Last Product Bought", Slug: "last_product_bought", Type: "text"},
		{Title: "Next Best Offer", Slug: "next_best_offer", Type: "text"},
		{Title: "Campaign Stage", Slug: "campaign_stage", Type: "select"},
		{Title: "Do Not Contact", Slug: "do_not_contact", Type: "select"},
		{Title: "Last Product Zoho ID", Slug: "last_product_zoho_id", Type: "text"},
		{Title: "Last Product Category", Slug: "last_product_category", Type: "text"},
		{Title: "Last Product", Slug: "last_product", Type: "record-reference", Config: map[string]interface{}{
			"record_reference": map[string]interface{}{
				"allowed_objects": []string{"products"},
			},
		}},
		{Title: "Last Stock Signal", Slug: "last_stock_signal", Type: "text"},
		{Title: "Last Signal At", Slug: "last_signal_at", Type: "timestamp"},
		{Title: "Recommended Action", Slug: "recommended_action", Type: "text"},
		{Title: "Recommended Product", Slug: "recommended_product", Type: "text"},
		{Title: "Recommendation Reason", Slug: "recommendation_reason", Type: "text"},
		{Title: "Recommendation Confidence", Slug: "recommendation_confidence", Type: "number"},
		{Title: "Last Recommendation At", Slug: "last_recommendation_at", Type: "timestamp"},
		{Title: "WhatsApp Template Required", Slug: "whatsapp_template_required", Type: "text"},
		{Title: "Bot Grade", Slug: "bot_grade", Type: "text"},
		{Title: "Last WhatsApp Reply At", Slug: "last_whatsapp_reply_at", Type: "timestamp"},
		{Title: "WhatsApp Intent", Slug: "whatsapp_intent", Type: "text"},
		{Title: "Conversation SID", Slug: "conversation_sid", Type: "text"},
		{Title: "Last WhatsApp Message", Slug: "last_whatsapp_message", Type: "text"},
		{Title: "Last Twilio Message SID", Slug: "last_twilio_message_sid", Type: "text"},
		{Title: "Last WhatsApp Status", Slug: "last_whatsapp_status", Type: "text"},
	}
	for _, a := range customerAttrs {
		createAttribute("objects", "customers", a)
	}
	for _, option := range []string{"Active", "Warm", "At Risk", "Risky", "Lapsed"} {
		createSelectOption("customers", "customer_status", option)
	}
	for _, option := range []string{"Yes", "No"} {
		createSelectOption("customers", "whatsapp_opt_in", option)
		createSelectOption("customers", "do_not_contact", option)
	}
	for _, option := range []string{"Not Started", "Queued", "Sent", "Replied", "Converted", "Paused"} {
		createSelectOption("customers", "campaign_stage", option)
	}

	// 4. Create attributes on the customer_purchases object.
	fmt.Println("\n=== Creating customer purchase attributes ===")
	purchaseAttrs := []attribute{
		{Title: "Zoho Purchase Line ID", Slug: "zoho_purchase_line_id", Type: "text", Unique: true, Required: true},
		{Title: "Name", Slug: "name", Type: "text", Required: true},
		{Title: "Zoho Invoice ID", Slug: "zoho_invoice_id", Type: "text"},
		{Title: "Invoice Date", Slug: "invoice_date", Type: "date"},
		{Title: "Zoho Customer ID", Slug: "zoho_customer_id", Type: "text"},
		{Title: "Customer Name", Slug: "customer_name", Type: "text"},
		{Title: "Customer", Slug: "customer", Type: "record-reference", Config: map[string]interface{}{
			"record_reference": map[string]interface{}{
				"allowed_objects": []string{"customers"},
			},
		}},
		{Title: "Zoho Product ID", Slug: "zoho_product_id", Type: "text"},
		{Title: "Product Name", Slug: "product_name", Type: "text"},
		{Title: "Product Category", Slug: "product_category", Type: "text"},
		{Title: "Product", Slug: "product", Type: "record-reference", Config: map[string]interface{}{
			"record_reference": map[string]interface{}{
				"allowed_objects": []string{"products"},
			},
		}},
		{Title: "Quantity", Slug: "quantity", Type: "number"},
		{Title: "Line Revenue", Slug: "line_revenue", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Invoice Total", Slug: "invoice_total", Type: "currency", Config: map[string]interface{}{
			"currency": map[string]interface{}{
				"default_currency_code": "KES",
				"display_type":          "symbol",
			},
		}},
		{Title: "Purchase Line Index", Slug: "purchase_line_index", Type: "number"},
	}
	for _, a := range purchaseAttrs {
		createAttribute("objects", "customer_purchases", a)
	}

	// 5. Create lists for workflow triggers.
	fmt.Println("\n=== Creating lists ===")
	lists := []list{
		{Name: "At Risk Customers", Slug: "at_risk_customers"},
		{Name: "Lapsed Customers", Slug: "lapsed_customers"},
		{Name: "Back In Stock Reachout", Slug: "back_in_stock_reachout"},
	}
	for _, l := range lists {
		createList(l)
	}

	// 6. Add product_name attribute to the back-in-stock list.
	fmt.Println("\n=== Adding list attributes ===")
	createAttribute("lists", "back_in_stock_reachout", attribute{
		Title: "Product Name",
		Slug:  "product_name",
		Type:  "text",
	})

	fmt.Println("\n=== Setup complete ===")
	fmt.Println("Your Attio workspace is ready. You can now run the sync service.")
	fmt.Println("\nNext steps in Attio UI:")
	fmt.Println("  1. Create a Workflow triggered by 'Entry created in At Risk Customers' → enroll in re-engagement sequence")
	fmt.Println("  2. Create a Workflow triggered by 'Entry created in Lapsed Customers' → enroll in win-back sequence")
	fmt.Println("  3. Create a Workflow triggered by 'Entry created in Back In Stock Reachout' → notify customer")
	fmt.Println("  4. Optionally: Workflow on 'Customer record updated' where customer_status changes → Slack notification")
}

type attribute struct {
	Title    string
	Slug     string
	Type     string
	Unique   bool
	Required bool
	Config   map[string]interface{}
}

type list struct {
	Name string
	Slug string
}

func createObject(slug, singular, plural string) {
	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"api_slug":      slug,
			"singular_noun": singular,
			"plural_noun":   plural,
		},
	}
	resp, err := attioPost("/objects", payload)
	if err != nil {
		log.Printf("  ERROR creating object %s: %v", slug, err)
		return
	}
	fmt.Printf("  Created object: %s (id: %s)\n", slug, extractID(resp, "object_id"))
}

func createAttribute(target, parent string, a attribute) {
	// Attio requires all fields to be present, not just the ones we care about.
	data := map[string]interface{}{
		"title":          a.Title,
		"description":    a.Title,
		"api_slug":       a.Slug,
		"type":           a.Type,
		"is_required":    a.Required,
		"is_unique":      a.Unique,
		"is_multiselect": false,
	}

	if a.Config != nil {
		data["config"] = a.Config
	} else {
		data["config"] = map[string]interface{}{}
	}

	path := fmt.Sprintf("/%s/%s/attributes", target, parent)
	_, err := attioPost(path, map[string]interface{}{"data": data})
	if err != nil {
		log.Printf("  ERROR creating attribute %s: %v", a.Slug, err)
		return
	}
	fmt.Printf("  Created attribute: %s (%s)\n", a.Slug, a.Type)
}

func createSelectOption(objectSlug, attributeSlug, title string) {
	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"title": title,
		},
	}
	path := fmt.Sprintf("/objects/%s/attributes/%s/options", objectSlug, attributeSlug)
	_, err := attioPost(path, payload)
	if err != nil {
		log.Printf("  ERROR creating %s option %q: %v", attributeSlug, title, err)
		return
	}
	fmt.Printf("  Created/verified %s option: %s\n", attributeSlug, title)
}

func createList(l list) {
	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"name":                    l.Name,
			"api_slug":                l.Slug,
			"parent_object":           "customers",
			"workspace_access":        "full-access",
			"workspace_member_access": []interface{}{},
		},
	}
	resp, err := attioPost("/lists", payload)
	if err != nil {
		log.Printf("  ERROR creating list %s: %v", l.Slug, err)
		return
	}
	fmt.Printf("  Created list: %s (id: %s)\n", l.Slug, extractID(resp, "list_id"))
}

func attioPost(path string, payload interface{}) (map[string]interface{}, error) {
	body, _ := json.Marshal(payload)

	req, err := http.NewRequest("POST", apiBase+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode == 409 {
		fmt.Printf("  Already exists, skipping\n")
		return nil, nil
	}

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var result map[string]interface{}
	json.Unmarshal(respBody, &result)
	return result, nil
}

func extractID(resp map[string]interface{}, key string) string {
	if resp == nil {
		return "unknown"
	}
	data, ok := resp["data"].(map[string]interface{})
	if !ok {
		return "unknown"
	}
	id, ok := data["id"].(map[string]interface{})
	if !ok {
		return "unknown"
	}
	if v, ok := id[key].(string); ok {
		return v
	}
	return "unknown"
}
