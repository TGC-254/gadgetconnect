package sync

import (
	"testing"
	"time"

	"gadgetconnect/internal/zoho"
)

func TestBuildProductSalesMetricsAggregatesUnitsOrdersAndRevenue(t *testing.T) {
	productByID := map[string]zoho.Product{
		"prod_1": {ID: "prod_1", Name: "iPhone 13"},
		"prod_2": {ID: "prod_2", Name: "iPhone Charger"},
	}
	productByName := map[string]zoho.Product{
		normalizeProductName("iPhone Charger"): {ID: "prod_2", Name: "iPhone Charger"},
	}

	metrics := buildProductSalesMetrics([]zoho.SalesOrder{
		{
			ID:          "order_1",
			GrandTotal:  100000,
			CreatedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			LineItems: []zoho.LineItem{
				{ProductID: "prod_1", ProductName: "iPhone 13", Quantity: 1, TotalPrice: 90000},
				{ProductName: "iPhone Charger", Quantity: 2, TotalPrice: 10000},
			},
		},
		{
			ID:          "order_2",
			GrandTotal:  90000,
			CreatedTime: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			LineItems: []zoho.LineItem{
				{ProductID: "prod_1", ProductName: "iPhone 13", Quantity: 1, TotalPrice: 90000},
			},
		},
	}, productByID, productByName)

	if got := metrics["prod_1"].UnitsSold; got != 2 {
		t.Fatalf("prod_1 units = %.2f, want 2", got)
	}
	if got := metrics["prod_1"].SalesCount; got != 2 {
		t.Fatalf("prod_1 sales count = %d, want 2", got)
	}
	if got := metrics["prod_1"].Revenue; got != 180000 {
		t.Fatalf("prod_1 revenue = %.2f, want 180000", got)
	}
	if got := metrics["prod_2"].UnitsSold; got != 2 {
		t.Fatalf("prod_2 units = %.2f, want 2", got)
	}
	if got := metrics["prod_2"].SalesCount; got != 1 {
		t.Fatalf("prod_2 sales count = %d, want 1", got)
	}
}

func TestProductAttioDataIncludesSalesMetrics(t *testing.T) {
	data := productAttioData(zoho.Product{
		ID:         "prod_1",
		Name:       "iPhone 13",
		QtyInStock: 5,
		Rate:       90000,
	}, productSalesMetrics{
		UnitsSold:  2,
		SalesCount: 2,
		Revenue:    180000,
	})

	if got := data["units_sold"]; got != 2.0 {
		t.Fatalf("units_sold = %v, want 2", got)
	}
	if got := data["sales_count"]; got != 2 {
		t.Fatalf("sales_count = %v, want 2", got)
	}
	if got := data["sales_revenue"]; got != 180000.0 {
		t.Fatalf("sales_revenue = %v, want 180000", got)
	}
}

func TestCustomerProductProfileDataIncludesReadableProductSummary(t *testing.T) {
	profiles := buildPurchaseProfiles([]zoho.SalesOrder{
		{
			ID:          "inv_1",
			ContactID:   "cust_1",
			ContactName: "Jane Customer",
			GrandTotal:  100000,
			CreatedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			LineItems: []zoho.LineItem{
				{ProductID: "prod_1", ProductName: "iPhone 13", Quantity: 1, TotalPrice: 90000},
				{ProductID: "prod_2", ProductName: "iPhone Charger", Quantity: 2, TotalPrice: 10000},
			},
		},
		{
			ID:          "inv_2",
			ContactID:   "cust_1",
			ContactName: "Jane Customer",
			GrandTotal:  5000,
			CreatedTime: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			LineItems: []zoho.LineItem{
				{ProductID: "prod_3", ProductName: "Phone Case", Quantity: 1, TotalPrice: 5000},
			},
		},
	}, nil, nil)

	data := map[string]interface{}{}
	addCustomerProductProfileData(data, profiles["cust_1"])

	if got := data["product_line_item_count"]; got != 3 {
		t.Fatalf("product_line_item_count = %v, want 3", got)
	}
	if got := data["distinct_products_bought"]; got != 3 {
		t.Fatalf("distinct_products_bought = %v, want 3", got)
	}
	if got := data["units_bought"]; got != 4.0 {
		t.Fatalf("units_bought = %v, want 4", got)
	}
	if got := data["all_products_bought"]; got != "iPhone 13, iPhone Charger, Phone Case" {
		t.Fatalf("all_products_bought = %q", got)
	}
}

func TestCustomerPurchaseAttioDataCreatesCuratedLineItemRecord(t *testing.T) {
	data, _, hasProduct := customerPurchaseAttioData(zoho.SalesOrder{
		ID:          "inv_1",
		ContactID:   "cust_1",
		ContactName: "Jane Customer",
		GrandTotal:  90000,
		CreatedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}, zoho.LineItem{
		ProductID:   "prod_1",
		ProductName: "iPhone 13",
		Quantity:    1,
		TotalPrice:  90000,
	}, 0, "attio_customer_1", "attio_product_1", nil, nil)

	if !hasProduct {
		t.Fatal("expected product lookup from product id")
	}
	if got := data["zoho_purchase_line_id"]; got != "inv_1:001:prod_1" {
		t.Fatalf("zoho_purchase_line_id = %q", got)
	}
	if got := data["product_name"]; got != "iPhone 13" {
		t.Fatalf("product_name = %q", got)
	}
	if got := data["customer"]; got == nil {
		t.Fatal("customer record reference missing")
	}
	if got := data["product"]; got == nil {
		t.Fatal("product record reference missing")
	}
}

func TestCustomerPurchaseAttioDataCanCreateUnlinkedCustomerPurchase(t *testing.T) {
	data, _, _ := customerPurchaseAttioData(zoho.SalesOrder{
		ID:          "inv_1",
		ContactID:   "cust_1",
		ContactName: "Jane Customer",
		GrandTotal:  90000,
		CreatedTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}, zoho.LineItem{
		ProductID:   "prod_1",
		ProductName: "iPhone 13",
		Quantity:    1,
		TotalPrice:  90000,
	}, 0, "", "", nil, nil)

	if got := data["zoho_customer_id"]; got != "cust_1" {
		t.Fatalf("zoho_customer_id = %q", got)
	}
	if _, ok := data["customer"]; ok {
		t.Fatal("customer record reference should be omitted when the Attio record ID is unavailable")
	}
}

func TestAttioRecordIDExtractsQueryResultID(t *testing.T) {
	got := attioRecordID(map[string]interface{}{
		"id": map[string]interface{}{
			"record_id": "attio_customer_1",
		},
	})
	if got != "attio_customer_1" {
		t.Fatalf("attioRecordID = %q", got)
	}
}
