package sync

import (
	"crypto/sha256"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/signals"
	"gadgetconnect/internal/state"
	"gadgetconnect/internal/zoho"
)

// List slugs in Attio that workflows/sequences trigger from.
// These must be created in the Attio UI first.
const (
	listAtRisk      = "at_risk_customers"
	listLapsed      = "lapsed_customers"
	listBackInStock = "back_in_stock_reachout"
)

// SyncSummary contains the results of a sync run for display on the dashboard.
type SyncSummary struct {
	CustomersTotal     int `json:"customers_total"`
	CustomersUpserted  int `json:"customers_upserted"`
	CustomersUnchanged int `json:"customers_unchanged"`
	CustomerErrors     int `json:"customer_errors"`
	ProductsTotal      int `json:"products_total"`
	ProductsUpserted   int `json:"products_upserted"`
	ProductsUnchanged  int `json:"products_unchanged"`
	ProductErrors      int `json:"product_errors"`
	StockEvents        int `json:"stock_events"`
	ContactsFetched    int `json:"contacts_fetched"`
	OrdersFetched      int `json:"orders_fetched"`
}

type Runner struct {
	zoho              *zoho.Client
	attio             *attio.Client
	store             state.StateStore
	lowStockThreshold int
	forceFullSync     bool
	customerLimit     int // 0 = unlimited; >0 = stop after N customers (for testing)
}

func NewRunner(z *zoho.Client, a *attio.Client, store state.StateStore, lowStockThreshold int, forceFullSync bool, customerLimit int) *Runner {
	return &Runner{
		zoho:              z,
		attio:             a,
		store:             store,
		lowStockThreshold: lowStockThreshold,
		forceFullSync:     forceFullSync,
		customerLimit:     customerLimit,
	}
}

func (r *Runner) Run() (*SyncSummary, error) {
	start := time.Now()
	log.Println("Starting sync run...")
	summary := &SyncSummary{}

	// Determine how far back to fetch orders (zero = first run, fetch all).
	lastSync, err := r.store.GetLastSyncTime()
	if err != nil {
		log.Printf("WARNING: could not read last sync time, performing full fetch: %v", err)
	}

	// Pre-load all record hashes and customer statuses in a single bulk query
	// each, replacing thousands of per-record DB round-trips in the loops below.
	allHashes, err := r.store.GetAllRecordHashes()
	if err != nil {
		log.Printf("WARNING: could not pre-load record hashes, falling back to per-record lookups: %v", err)
		allHashes = map[string]string{}
	}
	log.Printf("Pre-loaded %d record hashes", len(allHashes))

	allStatuses, err := r.store.GetAllCustomerStatuses()
	if err != nil {
		log.Printf("WARNING: could not pre-load customer statuses: %v", err)
		allStatuses = map[string]string{}
	}

	// 1. Fetch sales orders from Zoho (incremental after first run).
	orders, err := r.zoho.FetchSalesOrders(lastSync)
	if err != nil {
		return nil, fmt.Errorf("fetching sales orders from Zoho: %w", err)
	}
	log.Printf("Fetched %d sales orders from Zoho", len(orders))

	// 2. Fetch products from Zoho.
	products, err := r.zoho.FetchProducts()
	if err != nil {
		return nil, fmt.Errorf("fetching products from Zoho: %w", err)
	}
	log.Printf("Fetched %d products from Zoho", len(products))

	// 2b. Fetch contacts from Zoho (for phone numbers and emails).
	contacts, err := r.zoho.FetchContacts()
	if err != nil {
		return nil, fmt.Errorf("fetching contacts from Zoho: %w", err)
	}
	log.Printf("Fetched %d contacts from Zoho", len(contacts))

	// Build contact lookup by ID.
	contactByID := make(map[string]zoho.Contact, len(contacts))
	for _, ct := range contacts {
		contactByID[ct.ID] = ct
	}

	// Extra phone fallbacks for records where the Zoho contact itself is blank.
	salesOrderPhones, err := r.zoho.FetchSalesOrderPhoneRecords()
	if err != nil {
		log.Printf("WARNING: could not fetch sales order phone records: %v", err)
	}
	deliveryPhones, err := r.zoho.FetchDeliveryPhoneRecords()
	if err != nil {
		log.Printf("WARNING: could not fetch delivery phone records: %v", err)
	}
	phoneByCustomer := phonesByCustomer(orders, salesOrderPhones, deliveryPhones)
	emailByCustomer := emailsByCustomer(orders)

	productByID := make(map[string]zoho.Product, len(products))
	productByName := make(map[string]zoho.Product, len(products))
	for _, p := range products {
		if p.ID != "" {
			productByID[p.ID] = p
		}
		if p.Name != "" {
			productByName[normalizeProductName(p.Name)] = p
		}
	}
	productSales := buildProductSalesMetrics(orders, productByID, productByName)

	latestOrderByCustomer := latestOrdersByCustomer(orders)
	purchaseProfiles := buildPurchaseProfiles(orders, productByID, productByName)

	// 3. Compute customer signals.
	customerSignals := signals.ComputeCustomerSignals(orders)
	log.Printf("Computed signals for %d customers", len(customerSignals))

	// 4. Detect stock events.
	stockEvents := signals.DetectStockEvents(products, r.store, r.lowStockThreshold)
	log.Printf("Detected %d stock events", len(stockEvents))

	// Build lookups for stock events.
	stockSignalsByProduct := make(map[string]string)
	backInStockProducts := make(map[string]string) // productID -> productName
	for _, ev := range stockEvents {
		stockSignalsByProduct[ev.ProductID] = ev.EventType
		if strings.HasPrefix(ev.EventType, "back_in_stock") {
			backInStockProducts[ev.ProductID] = ev.ProductName
		}
	}

	// Pre-build per-customer stock signal and back-in-stock lookups.
	// Replaces two O(customers × orders) inner scans with a single O(orders) pass.
	stockSignalByCustomer := make(map[string]string, len(customerSignals))
	// backInStockByCustomer: customer → deduplicated set of product names.
	backInStockByCustomer := make(map[string]map[string]struct{})
	for _, o := range orders {
		if o.ContactID == "" {
			continue
		}
		// Stock signal: use each customer's most recent matching order (orders are newest-first).
		if len(o.LineItems) > 0 {
			if s, ok := stockSignalsByProduct[o.LineItems[0].ProductID]; ok {
				stockSignalByCustomer[o.ContactID] = s
			}
		}
		for _, li := range o.LineItems {
			if _, ok := backInStockProducts[li.ProductID]; ok {
				if backInStockByCustomer[o.ContactID] == nil {
					backInStockByCustomer[o.ContactID] = make(map[string]struct{})
				}
				backInStockByCustomer[o.ContactID][li.ProductID] = struct{}{}
			}
		}
	}

	productRecordIDs, productsUpserted, productsSkipped, productErrors := r.syncProductCatalog(products, productSales, allHashes)

	// pendingHashes and pendingStatuses are collected during the loop and
	// flushed in two batch DB calls at the end — replaces 600+ individual round-trips.
	pendingHashes := make(map[string]string, len(customerSignals))
	pendingStatuses := make(map[string]string, len(customerSignals))

	// 5. Upsert each customer signal into Attio.
	// Track status transitions and stock signals to drive list enrollment + notes.
	var upsertErrors, skipped, upserted int
	customerRecordIDs := make(map[string]string, len(customerSignals))
	for i, sig := range customerSignals {
		if r.customerLimit > 0 && i >= r.customerLimit {
			log.Printf("SYNC_LIMIT reached (%d); stopping customer loop early", r.customerLimit)
			break
		}
		latestOrder := latestOrderByCustomer[sig.ZohoCustomerID]

		// Use pre-built map instead of scanning all orders per customer.
		lastStockSignal := stockSignalByCustomer[sig.ZohoCustomerID]

		// Resolve contact details (phone, email) from Zoho contacts.
		ct := contactByID[sig.ZohoCustomerID]
		customerName := firstNonBlank(sig.ContactName, ct.Name, latestOrder.ContactName, "Zoho customer "+sig.ZohoCustomerID)
		customerEmail := firstNonBlank(ct.Email, emailByCustomer[sig.ZohoCustomerID])
		customerPhone := firstNonBlank(ct.Phone, phoneByCustomer[sig.ZohoCustomerID])
		lastProductName, lastProduct, hasLastProduct := resolveLastProduct(sig.LastProductBought, latestOrder, productByID, productByName)
		profile, hasProfile := purchaseProfiles[sig.ZohoCustomerID]

		// Add a timestamp so Attio workflows can filter on recency.
		data := map[string]interface{}{
			"zoho_customer_id":         sig.ZohoCustomerID,
			"name":                     customerName,
			"last_purchase_date":       sig.LastPurchaseDate.Format("2006-01-02"),
			"days_since_last_purchase": sig.DaysSinceLastPurch,
			"purchase_count":           sig.PurchaseCount,
			"invoice_count":            sig.PurchaseCount,
			"total_spent":              roundCurrency(sig.TotalSpent),
			"average_order_value":      roundCurrency(sig.AverageOrderValue),
			"customer_status":          sig.CustomerStatus,
			"last_product_bought":      lastProductName,
			"last_stock_signal":        lastStockSignal,
			"last_signal_at":           time.Now().Format(time.RFC3339),
			"last_salesperson":         latestOrder.SalespersonName,
			"last_reference_number":    latestOrder.ReferenceNumber,
		}
		if customerPhone != "" {
			data["phone"] = customerPhone
		}
		if customerEmail != "" {
			data["email"] = customerEmail
		}
		if hasLastProduct {
			data["last_product_zoho_id"] = lastProduct.ID
		}
		if hasProfile {
			addCustomerProductProfileData(data, profile)
		}

		// Delta check: skip if nothing material changed.
		// Use pre-loaded hash map instead of a DB query per customer.
		hash := hashRecord(data)
		prevHash := allHashes[sig.ZohoCustomerID]
		if !r.forceFullSync && hash == prevHash {
			if hasProfile && profile.ProductLineItems > 0 {
				recordID, err := r.findCustomerRecordID(sig.ZohoCustomerID)
				if err != nil {
					log.Printf("WARNING: could not look up unchanged customer %s in Attio: %v", sig.ZohoCustomerID, err)
				} else if recordID != "" {
					customerRecordIDs[sig.ZohoCustomerID] = recordID
				}
			}
			skipped++
			continue
		}

		// Use pre-loaded status map instead of a DB query per customer.
		prevStatus := allStatuses[sig.ZohoCustomerID]

		productLinkComplete := true
		if hasLastProduct {
			productLinkComplete = false
			productRecordID, err := r.ensureProductRecordID(lastProduct, productRecordIDs, productSales)
			if err != nil {
				log.Printf("WARNING: could not upsert product %s (%s): %v", lastProduct.ID, lastProduct.Name, err)
			}
			if productRecordID != "" {
				data["last_product"] = []map[string]string{{
					"target_object":    "products",
					"target_record_id": productRecordID,
				}}
				productLinkComplete = true
			}
		}

		recordID, err := r.attio.UpsertRecordReturningID("customers", "zoho_customer_id", data)
		if err != nil {
			log.Printf("ERROR upserting customer %s: %v", sig.ZohoCustomerID, err)
			upsertErrors++
			continue
		}
		customerRecordIDs[sig.ZohoCustomerID] = recordID

		// --- Workflow triggers via list enrollment + notes ---

		// Status transition: customer just became At Risk.
		if sig.CustomerStatus == "At Risk" && prevStatus != "At Risk" {
			if err := r.attio.AddRecordToList(listAtRisk, "customers", recordID, nil); err != nil {
				log.Printf("WARNING: could not add %s to at-risk list: %v", sig.ZohoCustomerID, err)
			}
			note := fmt.Sprintf(
				"Customer moved from %q to At Risk. Last purchase was %d days ago (%.2f total spent across %d orders). Last product: %s.",
				prevStatus, sig.DaysSinceLastPurch, sig.TotalSpent, sig.PurchaseCount, lastProductName,
			)
			if err := r.attio.CreateNote("customers", recordID, "At Risk Alert", note); err != nil {
				log.Printf("WARNING: could not create note for %s: %v", sig.ZohoCustomerID, err)
			}
		}

		// Status transition: customer lapsed.
		if sig.CustomerStatus == "Lapsed" && prevStatus != "Lapsed" {
			if err := r.attio.AddRecordToList(listLapsed, "customers", recordID, nil); err != nil {
				log.Printf("WARNING: could not add %s to lapsed list: %v", sig.ZohoCustomerID, err)
			}
			note := fmt.Sprintf(
				"Customer lapsed after %d days of inactivity. Lifetime value: %.2f across %d orders.",
				sig.DaysSinceLastPurch, sig.TotalSpent, sig.PurchaseCount,
			)
			if err := r.attio.CreateNote("customers", recordID, "Customer Lapsed", note); err != nil {
				log.Printf("WARNING: could not create note for %s: %v", sig.ZohoCustomerID, err)
			}
		}

		// Back-in-stock: use pre-built map instead of scanning all orders per customer.
		for productID := range backInStockByCustomer[sig.ZohoCustomerID] {
			productName := backInStockProducts[productID]
			if err := r.attio.AddRecordToList(listBackInStock, "customers", recordID, map[string]interface{}{
				"product_name": productName,
			}); err != nil {
				log.Printf("WARNING: could not add %s to back-in-stock list: %v", sig.ZohoCustomerID, err)
			}
			note := fmt.Sprintf("%s is back in stock — this customer previously purchased it.", productName)
			if err := r.attio.CreateNote("customers", recordID, "Back in Stock: "+productName, note); err != nil {
				log.Printf("WARNING: could not create note for %s: %v", sig.ZohoCustomerID, err)
			}
		}

		if profile, ok := purchaseProfiles[sig.ZohoCustomerID]; ok {
			note := formatPurchaseProfileNote(profile)
			noteHash := hashString(note)
			noteKey := "customer_profile_note:" + sig.ZohoCustomerID
			// Use pre-loaded hash map for the note key too.
			prevNoteHash := allHashes[noteKey]
			if noteHash != prevNoteHash {
				if err := r.attio.CreateNote("customers", recordID, "Zoho Purchase Profile", note); err != nil {
					log.Printf("WARNING: could not create purchase profile note for %s: %v", sig.ZohoCustomerID, err)
				} else {
					// Queue for batch flush.
					pendingHashes[noteKey] = noteHash
				}
			}
		}

		// Queue hash and status for batch flush — no per-record DB calls here.
		if productLinkComplete {
			pendingHashes[sig.ZohoCustomerID] = hash
		} else {
			log.Printf("WARNING: product link incomplete for customer %s; leaving hash stale so the link is retried", sig.ZohoCustomerID)
		}
		pendingStatuses[sig.ZohoCustomerID] = sig.CustomerStatus
		upserted++
	}

	// Batch-flush all hash and status updates — 2 DB calls replace 600+.
	if len(pendingHashes) > 0 {
		if err := r.store.SetRecordHashes(pendingHashes); err != nil {
			log.Printf("WARNING: batch hash flush failed: %v", err)
		}
	}
	if len(pendingStatuses) > 0 {
		if err := r.store.SetCustomerStatuses(pendingStatuses); err != nil {
			log.Printf("WARNING: batch status flush failed: %v", err)
		}
	}

	purchasesUpserted, purchasesSkipped, purchaseErrors := r.syncCustomerPurchases(orders, productByID, productByName, customerRecordIDs, productRecordIDs, productSales)
	log.Printf("Customer purchase sync: %d upserted, %d unchanged, %d errors", purchasesUpserted, purchasesSkipped, purchaseErrors)

	// 6. Update sync timestamp.
	if err := r.store.SetLastSyncTime(time.Now()); err != nil {
		log.Printf("ERROR persisting sync time: %v", err)
	}

	elapsed := time.Since(start)
	var logMsg strings.Builder
	fmt.Fprintf(&logMsg, "Sync complete in %v: %d customers (%d upserted, %d unchanged)",
		elapsed, len(customerSignals), upserted, skipped)
	if upsertErrors > 0 {
		fmt.Fprintf(&logMsg, ", %d errors", upsertErrors)
	}
	if len(stockEvents) > 0 {
		fmt.Fprintf(&logMsg, ", %d stock events", len(stockEvents))
	}
	fmt.Fprintf(&logMsg, ", products: %d upserted, %d unchanged", productsUpserted, productsSkipped)
	if productErrors > 0 {
		fmt.Fprintf(&logMsg, ", %d product errors", productErrors)
	}
	if r.forceFullSync {
		fmt.Fprintf(&logMsg, ", force sync enabled")
	}
	log.Println(logMsg.String())

	summary.CustomersTotal = len(customerSignals)
	summary.CustomersUpserted = upserted
	summary.CustomersUnchanged = skipped
	summary.CustomerErrors = upsertErrors
	summary.ProductsTotal = len(products)
	summary.ProductsUpserted = productsUpserted
	summary.ProductsUnchanged = productsSkipped
	summary.ProductErrors = productErrors
	summary.StockEvents = len(stockEvents)
	summary.ContactsFetched = len(contacts)
	summary.OrdersFetched = len(orders)

	return summary, nil
}

func (r *Runner) syncProductCatalog(products []zoho.Product, productSales map[string]productSalesMetrics, allHashes map[string]string) (map[string]string, int, int, int) {
	recordIDs := make(map[string]string)
	var upserted, skipped, errors int

	for i, p := range products {
		if p.ID == "" {
			continue
		}

		data := productAttioData(p, productSales[p.ID])
		hash := hashData(data, productHashKeys())
		prevHash := allHashes["product:"+p.ID]
		if !r.forceFullSync && hash == prevHash {
			skipped++
			continue
		}

		recordID, err := r.attio.UpsertRecordReturningID("products", "zoho_product_id", data)
		if err != nil {
			log.Printf("ERROR upserting product %s (%s): %v", p.ID, p.Name, err)
			errors++
			continue
		}

		recordIDs[p.ID] = recordID
		if err := r.store.SetRecordHash("product:"+p.ID, hash); err != nil {
			log.Printf("WARNING: could not persist product hash for %s: %v", p.ID, err)
		}
		upserted++

		if upserted > 0 && upserted%500 == 0 {
			log.Printf("Upserted %d products into Attio (%d/%d scanned)", upserted, i+1, len(products))
		}
	}

	log.Printf("Product catalog sync: %d upserted, %d unchanged, %d errors", upserted, skipped, errors)
	return recordIDs, upserted, skipped, errors
}

func (r *Runner) ensureProductRecordID(product zoho.Product, recordIDs map[string]string, productSales map[string]productSalesMetrics) (string, error) {
	if product.ID == "" {
		return "", nil
	}
	if recordID, ok := recordIDs[product.ID]; ok {
		return recordID, nil
	}

	data := productAttioData(product, productSales[product.ID])
	recordID, err := r.attio.UpsertRecordReturningID("products", "zoho_product_id", data)
	if err != nil {
		return "", err
	}
	recordIDs[product.ID] = recordID

	hash := hashData(data, productHashKeys())
	if err := r.store.SetRecordHash("product:"+product.ID, hash); err != nil {
		log.Printf("WARNING: could not persist product hash for %s: %v", product.ID, err)
	}
	return recordID, nil
}

func (r *Runner) syncCustomerPurchases(orders []zoho.SalesOrder, productByID, productByName map[string]zoho.Product, customerRecordIDs, productRecordIDs map[string]string, productSales map[string]productSalesMetrics) (int, int, int) {
	var upserted, skipped, errors int
	for _, order := range orders {
		if order.ContactID == "" {
			continue
		}
		customerRecordID := customerRecordIDs[order.ContactID]
		for lineIndex, item := range order.LineItems {
			data, product, hasProduct := customerPurchaseAttioData(order, item, lineIndex, customerRecordID, "", productByID, productByName)
			if hasProduct {
				productRecordID, err := r.ensureProductRecordID(product, productRecordIDs, productSales)
				if err != nil {
					log.Printf("WARNING: could not upsert purchase product %s (%s): %v", product.ID, product.Name, err)
				} else if productRecordID != "" {
					data["product"] = []map[string]string{{
						"target_object":    "products",
						"target_record_id": productRecordID,
					}}
				}
			}

			lineID := fmt.Sprint(data["zoho_purchase_line_id"])
			hash := hashData(data, customerPurchaseHashKeys())
			prevHash, _ := r.store.GetRecordHash("customer_purchase:" + lineID)
			if !r.forceFullSync && hash == prevHash {
				skipped++
				continue
			}

			if _, err := r.attio.UpsertRecordReturningID("customer_purchases", "zoho_purchase_line_id", data); err != nil {
				log.Printf("ERROR upserting customer purchase %s: %v", lineID, err)
				errors++
				continue
			}
			if err := r.store.SetRecordHash("customer_purchase:"+lineID, hash); err != nil {
				log.Printf("WARNING: could not persist customer purchase hash for %s: %v", lineID, err)
			}
			upserted++
		}
	}
	return upserted, skipped, errors
}

func (r *Runner) findCustomerRecordID(customerID string) (string, error) {
	if customerID == "" {
		return "", nil
	}
	record, err := r.attio.FindRecordByAttribute("customers", "zoho_customer_id", customerID)
	if err != nil || record == nil {
		return "", err
	}
	return attioRecordID(record), nil
}

func attioRecordID(record map[string]interface{}) string {
	id, ok := record["id"].(map[string]interface{})
	if !ok {
		return ""
	}
	if recordID, ok := id["record_id"].(string); ok {
		return recordID
	}
	return ""
}

func customerPurchaseAttioData(order zoho.SalesOrder, item zoho.LineItem, lineIndex int, customerRecordID string, productRecordID string, productByID, productByName map[string]zoho.Product) (map[string]interface{}, zoho.Product, bool) {
	productName := resolvedLineItemName(item, productByID, productByName)
	if productName == "" {
		productName = firstNonBlank(item.ProductName, "Unknown product")
	}
	quantity := item.Quantity
	if quantity <= 0 {
		quantity = 1
	}
	lineRevenue := lineItemRevenue(item, order)
	lineID := customerPurchaseLineID(order, item, lineIndex, productName)

	data := map[string]interface{}{
		"zoho_purchase_line_id": lineID,
		"name":                  fmt.Sprintf("%s - %s", firstNonBlank(order.ContactName, order.ContactID), productName),
		"zoho_invoice_id":       order.ID,
		"zoho_customer_id":      order.ContactID,
		"customer_name":         order.ContactName,
		"product_name":          productName,
		"quantity":              roundQuantity(quantity),
		"line_revenue":          roundCurrency(lineRevenue),
		"invoice_total":         roundCurrency(order.GrandTotal),
		"purchase_line_index":   lineIndex + 1,
		"salesperson_name":      order.SalespersonName,
		"reference_number":      order.ReferenceNumber,
		"invoice_notes":         truncateString(order.Notes, 500),
	}
	if !order.CreatedTime.IsZero() {
		data["invoice_date"] = order.CreatedTime.Format("2006-01-02")
	}
	if item.ProductID != "" {
		data["zoho_product_id"] = item.ProductID
	}
	data["product_category"] = inferCategory(productName)
	if customerRecordID != "" {
		data["customer"] = []map[string]string{{
			"target_object":    "customers",
			"target_record_id": customerRecordID,
		}}
	}
	if productRecordID != "" {
		data["product"] = []map[string]string{{
			"target_object":    "products",
			"target_record_id": productRecordID,
		}}
	}

	if item.ProductID != "" {
		if product, ok := productByID[item.ProductID]; ok {
			return data, product, true
		}
		return data, zoho.Product{ID: item.ProductID, Name: productName}, true
	}
	if product, ok := productByName[normalizeProductName(productName)]; ok {
		data["zoho_product_id"] = product.ID
		return data, product, true
	}
	return data, zoho.Product{}, false
}

func customerPurchaseHashKeys() []string {
	return []string{
		"zoho_purchase_line_id", "name", "zoho_invoice_id", "invoice_date",
		"zoho_customer_id", "customer_name", "zoho_product_id", "product_name",
		"product_category", "quantity", "line_revenue", "invoice_total",
		"purchase_line_index", "customer", "product",
		"salesperson_name", "reference_number", "invoice_notes",
	}
}

func customerPurchaseLineID(order zoho.SalesOrder, item zoho.LineItem, lineIndex int, productName string) string {
	orderID := firstNonBlank(order.ID, order.ContactID+":"+order.CreatedTime.Format("2006-01-02"))
	productKey := firstNonBlank(item.ProductID, normalizeProductName(productName))
	return fmt.Sprintf("%s:%03d:%s", orderID, lineIndex+1, productKey)
}

type productSalesMetrics struct {
	UnitsSold  float64
	SalesCount int
	Revenue    float64
}

func productAttioData(p zoho.Product, sales productSalesMetrics) map[string]interface{} {
	name := firstNonBlank(p.Name, "Zoho product "+p.ID)
	stock := maxInt(p.QtyInStock, 0)
	price := roundCurrency(p.Rate)
	brand := inferBrand(name)
	category := inferCategory(name)

	return map[string]interface{}{
		"zoho_product_id":    p.ID,
		"name":               name,
		"title":              name,
		"model":              name,
		"category":           category,
		"brand":              brand,
		"imei_serial_number": "ZOHO-" + p.ID,
		"sku":                p.SKU,
		"status":             p.Status,
		"rate":               price,
		"price":              price,
		"price_4":            price,
		"stock":              stock,
		"stock_2":            stock,
		"stock_on_hand":      stock,
		"units_sold":         roundQuantity(sales.UnitsSold),
		"sales_count":        sales.SalesCount,
		"sales_revenue":      roundCurrency(sales.Revenue),
	}
}

func productHashKeys() []string {
	return []string{
		"zoho_product_id", "name", "title", "model", "category", "brand",
		"imei_serial_number", "sku", "status", "rate", "price", "price_4",
		"stock", "stock_2", "stock_on_hand",
		"units_sold", "sales_count", "sales_revenue",
	}
}

func buildProductSalesMetrics(orders []zoho.SalesOrder, productByID, productByName map[string]zoho.Product) map[string]productSalesMetrics {
	type accumulator struct {
		productSalesMetrics
		orderIDs map[string]struct{}
	}

	metrics := make(map[string]*accumulator)
	for _, order := range orders {
		seenInOrder := make(map[string]struct{})
		for _, item := range order.LineItems {
			productID := salesMetricProductID(item, productByID, productByName)
			if productID == "" {
				continue
			}
			acc, ok := metrics[productID]
			if !ok {
				acc = &accumulator{orderIDs: make(map[string]struct{})}
				metrics[productID] = acc
			}

			quantity := item.Quantity
			if quantity <= 0 {
				quantity = 1
			}
			acc.UnitsSold += quantity
			acc.Revenue += lineItemRevenue(item, order)
			if _, ok := seenInOrder[productID]; !ok {
				acc.orderIDs[orderMetricID(order)] = struct{}{}
				seenInOrder[productID] = struct{}{}
			}
		}
	}

	result := make(map[string]productSalesMetrics, len(metrics))
	for productID, acc := range metrics {
		acc.SalesCount = len(acc.orderIDs)
		result[productID] = acc.productSalesMetrics
	}
	return result
}

func salesMetricProductID(item zoho.LineItem, productByID, productByName map[string]zoho.Product) string {
	if item.ProductID != "" {
		if product, ok := productByID[item.ProductID]; ok {
			return product.ID
		}
		return item.ProductID
	}
	if product, ok := productByName[normalizeProductName(item.ProductName)]; ok {
		return product.ID
	}
	return ""
}

func lineItemRevenue(item zoho.LineItem, order zoho.SalesOrder) float64 {
	if item.TotalPrice > 0 {
		return item.TotalPrice
	}
	if len(order.LineItems) == 1 {
		return order.GrandTotal
	}
	return 0
}

func orderMetricID(order zoho.SalesOrder) string {
	if order.ID != "" {
		return order.ID
	}
	return fmt.Sprintf("%s:%s:%.2f", order.ContactID, order.CreatedTime.Format(time.RFC3339), order.GrandTotal)
}

// hashRecord produces a stable hash of the record values so we can
// detect whether anything changed since the last sync.
// Excludes last_signal_at since that changes every run.
func hashRecord(data map[string]interface{}) string {
	return hashData(data, []string{
		"zoho_customer_id", "name", "phone", "email",
		"last_purchase_date", "days_since_last_purchase",
		"purchase_count", "invoice_count", "total_spent", "average_order_value",
		"customer_status", "last_product_bought", "last_product_zoho_id",
		"last_stock_signal", "product_line_item_count", "distinct_products_bought",
		"units_bought", "all_products_bought", "top_products_bought", "recent_products_bought",
		"last_salesperson", "last_reference_number",
	})
}

func hashData(data map[string]interface{}, keys []string) string {
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%v;", k, data[k])
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func hashString(value string) string {
	h := sha256.Sum256([]byte(value))
	return fmt.Sprintf("%x", h[:])
}

func latestOrdersByCustomer(orders []zoho.SalesOrder) map[string]zoho.SalesOrder {
	latest := make(map[string]zoho.SalesOrder)
	for _, o := range orders {
		if o.ContactID == "" {
			continue
		}
		prev, ok := latest[o.ContactID]
		if !ok || o.CreatedTime.After(prev.CreatedTime) {
			latest[o.ContactID] = o
		}
	}
	return latest
}

type contactDetailCandidate struct {
	value     string
	createdAt time.Time
}

func phonesByCustomer(orders []zoho.SalesOrder, recordGroups ...[]zoho.PhoneRecord) map[string]string {
	candidates := make(map[string]contactDetailCandidate)
	for _, order := range orders {
		putNewestContactDetail(candidates, order.ContactID, order.CustomerPhone, order.CreatedTime)
	}
	for _, records := range recordGroups {
		for _, record := range records {
			putNewestContactDetail(candidates, record.CustomerID, record.Phone, record.CreatedAt)
		}
	}
	return contactDetailValues(candidates)
}

func emailsByCustomer(orders []zoho.SalesOrder) map[string]string {
	candidates := make(map[string]contactDetailCandidate)
	for _, order := range orders {
		putNewestContactDetail(candidates, order.ContactID, order.CustomerEmail, order.CreatedTime)
	}
	return contactDetailValues(candidates)
}

func putNewestContactDetail(candidates map[string]contactDetailCandidate, customerID, value string, createdAt time.Time) {
	customerID = strings.TrimSpace(customerID)
	value = strings.TrimSpace(value)
	if customerID == "" || value == "" {
		return
	}
	current, ok := candidates[customerID]
	if !ok || current.createdAt.IsZero() || createdAt.After(current.createdAt) {
		candidates[customerID] = contactDetailCandidate{value: value, createdAt: createdAt}
	}
}

func contactDetailValues(candidates map[string]contactDetailCandidate) map[string]string {
	values := make(map[string]string, len(candidates))
	for customerID, candidate := range candidates {
		values[customerID] = candidate.value
	}
	return values
}

func resolveLastProduct(name string, order zoho.SalesOrder, productByID, productByName map[string]zoho.Product) (string, zoho.Product, bool) {
	if len(order.LineItems) == 0 {
		return name, zoho.Product{}, false
	}

	li := order.LineItems[0]
	if li.ProductName != "" {
		name = li.ProductName
	}
	if p, ok := productByID[li.ProductID]; ok {
		if name == "" {
			name = p.Name
		}
		return name, p, true
	}
	if p, ok := productByName[normalizeProductName(li.ProductName)]; ok {
		return firstNonBlank(name, p.Name), p, true
	}
	return name, zoho.Product{}, false
}

type purchaseProfile struct {
	CustomerID          string
	OrderCount          int
	ProductLineItems    int
	DistinctProducts    int
	UnitsBought         float64
	TotalSpent          float64
	AverageOrderValue   float64
	LastPurchaseDate    time.Time
	LastProductName     string
	AllProducts         []string
	TopProducts         []productPurchase
	RecentPurchases     []recentPurchase
	MissingProductCount int
}

type productPurchase struct {
	Name     string
	Quantity float64
	Spend    float64
	Orders   int
}

type recentPurchase struct {
	Date     time.Time
	Products []string
	Total    float64
}

func buildPurchaseProfiles(orders []zoho.SalesOrder, productByID, productByName map[string]zoho.Product) map[string]purchaseProfile {
	type profileAcc struct {
		profile  purchaseProfile
		products map[string]*productPurchase
		recent   []recentPurchase
	}

	byCustomer := make(map[string]*profileAcc)
	for _, order := range orders {
		if order.ContactID == "" {
			continue
		}

		acc, ok := byCustomer[order.ContactID]
		if !ok {
			acc = &profileAcc{
				profile:  purchaseProfile{CustomerID: order.ContactID},
				products: make(map[string]*productPurchase),
			}
			byCustomer[order.ContactID] = acc
		}

		acc.profile.OrderCount++
		acc.profile.TotalSpent += order.GrandTotal
		if order.CreatedTime.After(acc.profile.LastPurchaseDate) {
			acc.profile.LastPurchaseDate = order.CreatedTime
			acc.profile.LastProductName = firstOrderProductName(order, productByID, productByName)
		}

		recent := recentPurchase{Date: order.CreatedTime, Total: order.GrandTotal}
		if len(order.LineItems) == 0 {
			acc.profile.MissingProductCount++
		}
		for _, li := range order.LineItems {
			name := resolvedLineItemName(li, productByID, productByName)
			if name == "" {
				acc.profile.MissingProductCount++
				continue
			}
			quantity := li.Quantity
			if quantity <= 0 {
				quantity = 1
			}
			acc.profile.ProductLineItems++
			acc.profile.UnitsBought += quantity

			key := firstNonBlank(li.ProductID, normalizeProductName(name))
			stat, ok := acc.products[key]
			if !ok {
				stat = &productPurchase{Name: name}
				acc.products[key] = stat
			}
			stat.Orders++
			stat.Quantity += quantity
			lineSpend := li.TotalPrice
			if lineSpend == 0 && len(order.LineItems) == 1 {
				lineSpend = order.GrandTotal
			}
			stat.Spend += lineSpend

			if !containsString(recent.Products, name) {
				recent.Products = append(recent.Products, name)
			}
		}
		acc.recent = append(acc.recent, recent)
	}

	profiles := make(map[string]purchaseProfile, len(byCustomer))
	for customerID, acc := range byCustomer {
		if acc.profile.OrderCount > 0 {
			acc.profile.AverageOrderValue = acc.profile.TotalSpent / float64(acc.profile.OrderCount)
		}

		var products []productPurchase
		for _, stat := range acc.products {
			products = append(products, *stat)
		}
		sort.Slice(products, func(i, j int) bool {
			if products[i].Spend == products[j].Spend {
				if products[i].Quantity == products[j].Quantity {
					return products[i].Name < products[j].Name
				}
				return products[i].Quantity > products[j].Quantity
			}
			return products[i].Spend > products[j].Spend
		})
		acc.profile.DistinctProducts = len(products)
		for _, product := range products {
			acc.profile.AllProducts = append(acc.profile.AllProducts, product.Name)
		}
		acc.profile.TopProducts = products
		if len(acc.profile.TopProducts) > 5 {
			acc.profile.TopProducts = acc.profile.TopProducts[:5]
		}

		sort.Slice(acc.recent, func(i, j int) bool {
			return acc.recent[i].Date.After(acc.recent[j].Date)
		})
		if len(acc.recent) > 5 {
			acc.recent = acc.recent[:5]
		}
		acc.profile.RecentPurchases = acc.recent

		profiles[customerID] = acc.profile
	}
	return profiles
}

func addCustomerProductProfileData(data map[string]interface{}, profile purchaseProfile) {
	data["product_line_item_count"] = profile.ProductLineItems
	data["distinct_products_bought"] = profile.DistinctProducts
	data["units_bought"] = roundQuantity(profile.UnitsBought)
	data["all_products_bought"] = joinLimited(profile.AllProducts, 2000)
	data["top_products_bought"] = joinLimited(formatProductPurchases(profile.TopProducts), 1200)
	data["recent_products_bought"] = joinLimited(formatRecentPurchases(profile.RecentPurchases), 1200)
}

func formatProductPurchases(products []productPurchase) []string {
	values := make([]string, 0, len(products))
	for _, product := range products {
		if product.Name == "" {
			continue
		}
		values = append(values, fmt.Sprintf("%s (qty %.0f, KES %.2f)", product.Name, product.Quantity, roundCurrency(product.Spend)))
	}
	return values
}

func formatRecentPurchases(purchases []recentPurchase) []string {
	values := make([]string, 0, len(purchases))
	for _, purchase := range purchases {
		if len(purchase.Products) == 0 {
			continue
		}
		values = append(values, fmt.Sprintf("%s: %s", purchase.Date.Format("2006-01-02"), strings.Join(purchase.Products, ", ")))
	}
	return values
}

func joinLimited(values []string, limit int) string {
	var b strings.Builder
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		next := value
		if b.Len() > 0 {
			next = ", " + next
		}
		if b.Len()+len(next) > limit {
			if b.Len() == 0 && limit > 0 {
				return next[:limit]
			}
			break
		}
		b.WriteString(next)
	}
	return b.String()
}

func formatPurchaseProfileNote(profile purchaseProfile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Purchase profile from Zoho Books\n\n")
	fmt.Fprintf(&b, "Summary\n")
	fmt.Fprintf(&b, "- Paid orders: %d\n", profile.OrderCount)
	fmt.Fprintf(&b, "- Product line items: %d\n", profile.ProductLineItems)
	fmt.Fprintf(&b, "- Distinct products: %d\n", profile.DistinctProducts)
	fmt.Fprintf(&b, "- Units bought: %.0f\n", profile.UnitsBought)
	fmt.Fprintf(&b, "- Lifetime spend: KES %.2f\n", roundCurrency(profile.TotalSpent))
	fmt.Fprintf(&b, "- Average order value: KES %.2f\n", roundCurrency(profile.AverageOrderValue))
	if !profile.LastPurchaseDate.IsZero() {
		fmt.Fprintf(&b, "- Last purchase: %s\n", profile.LastPurchaseDate.Format("2006-01-02"))
	}
	if profile.LastProductName != "" {
		fmt.Fprintf(&b, "- Last product: %s\n", profile.LastProductName)
	}

	if len(profile.TopProducts) > 0 {
		fmt.Fprintf(&b, "\nTop products\n")
		for i, p := range profile.TopProducts {
			fmt.Fprintf(&b, "%d. %s - qty %.0f, KES %.2f across %d line(s)\n", i+1, p.Name, p.Quantity, roundCurrency(p.Spend), p.Orders)
		}
	}

	if len(profile.RecentPurchases) > 0 {
		fmt.Fprintf(&b, "\nRecent purchases\n")
		for _, p := range profile.RecentPurchases {
			products := "Product details unavailable"
			if len(p.Products) > 0 {
				products = strings.Join(p.Products, ", ")
			}
			fmt.Fprintf(&b, "- %s - %s - KES %.2f\n", p.Date.Format("2006-01-02"), products, roundCurrency(p.Total))
		}
	}

	if profile.MissingProductCount > 0 {
		fmt.Fprintf(&b, "\nNote: %d order(s) did not include product line details in the Zoho invoice list response.\n", profile.MissingProductCount)
	}
	return b.String()
}

func firstOrderProductName(order zoho.SalesOrder, productByID, productByName map[string]zoho.Product) string {
	if len(order.LineItems) == 0 {
		return ""
	}
	return resolvedLineItemName(order.LineItems[0], productByID, productByName)
}

func resolvedLineItemName(li zoho.LineItem, productByID, productByName map[string]zoho.Product) string {
	if p, ok := productByID[li.ProductID]; ok {
		return firstNonBlank(li.ProductName, p.Name)
	}
	if p, ok := productByName[normalizeProductName(li.ProductName)]; ok {
		return firstNonBlank(li.ProductName, p.Name)
	}
	return li.ProductName
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func normalizeProductName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func roundCurrency(value float64) float64 {
	return math.Round(value*100) / 100
}

func roundQuantity(value float64) float64 {
	return math.Round(value*100) / 100
}

func inferBrand(productName string) string {
	lower := strings.ToLower(productName)
	brands := []struct {
		Name     string
		Keywords []string
	}{
		{"Apple", []string{"apple", "iphone", "ipad", "macbook", "airpods", "airtag", "magsafe", "earpods"}},
		{"Samsung", []string{"samsung", "galaxy", "odyssey"}},
		{"Xiaomi", []string{"xiaomi", "redmi", "mi ", "mi-", "poco"}},
		{"HP", []string{"hp ", "hewlett"}},
		{"Dell", []string{"dell", "latitude", "inspiron", "xps"}},
		{"Lenovo", []string{"lenovo", "thinkpad", "ideapad"}},
		{"Acer", []string{"acer", "swift", "aspire"}},
		{"Asus", []string{"asus", "rog", "zenbook"}},
		{"Amazon", []string{"amazon", "kindle", "echo dot", "fire hd", "fire 7"}},
		{"Amazfit", []string{"amazfit", "zepp"}},
		{"Sony", []string{"sony", "playstation", "ps5", "ps4"}},
		{"JBL", []string{"jbl"}},
		{"Anker", []string{"anker"}},
		{"Logitech", []string{"logitech"}},
		{"Huawei", []string{"huawei"}},
		{"Nokia", []string{"nokia"}},
		{"Oppo", []string{"oppo"}},
		{"Tecno", []string{"tecno"}},
		{"Infinix", []string{"infinix"}},
		{"Google", []string{"google", "pixel"}},
		{"Microsoft", []string{"microsoft", "surface", "xbox"}},
		{"OnePlus", []string{"oneplus"}},
		{"Realme", []string{"realme"}},
		{"Motorola", []string{"motorola", "moto "}},
		{"Canon", []string{"canon"}},
		{"Epson", []string{"epson"}},
		{"LG", []string{"lg "}},
		{"Hisense", []string{"hisense"}},
		{"TCL", []string{"tcl"}},
	}
	for _, brand := range brands {
		for _, keyword := range brand.Keywords {
			if strings.Contains(lower, keyword) {
				return brand.Name
			}
		}
	}
	return "Generic"
}

func inferCategory(productName string) string {
	lower := strings.ToLower(productName)
	switch {
	case containsAny(lower, "iphone", "samsung a", "samsung s", "galaxy", "redmi", "tecno", "infinix", "oppo", "oneplus", "pixel", "nokia", "phone"):
		return "Phones"
	case containsAny(lower, "ipad", "tablet", "fire hd", "fire 7"):
		return "Tablets"
	case containsAny(lower, "macbook", "laptop", "thinkpad", "ideapad", "latitude", "inspiron", "xps", "swift", "zenbook", "ram", "ssd", "screen"):
		return "Computers"
	case containsAny(lower, "watch", "amazfit", "fitbit", "band"):
		return "Smartwatches"
	case containsAny(lower, "airpods", "earpods", "speaker", "headphone", "earphone", "jbl"):
		return "Audio"
	case containsAny(lower, "charger", "adapter", "power bank", "power cable", "magsafe", "plug", "cable", "dock"):
		return "Power & Chargers"
	case containsAny(lower, "case", "sleeve", "cover", "holder", "protector", "bag"):
		return "Accessories"
	case containsAny(lower, "tv", "monitor", "display", "stand", "cart"):
		return "TV & Display"
	case containsAny(lower, "router", "wi-fi", "wifi", "ethernet", "cat 6", "patch cord"):
		return "Networking"
	case containsAny(lower, "playstation", "ps5", "ps4", "xbox", "gaming"):
		return "Gaming"
	case containsAny(lower, "perfume", "parfum", "eau de", "vip black"):
		return "Perfume"
	case containsAny(lower, "solder", "knife set", "endoscope", "repair", "battery"):
		return "Components & Repair"
	case containsAny(lower, "basket", "ladder", "pos system", "mat"):
		return "Home & Office"
	default:
		return "Other"
	}
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
