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
}

func NewRunner(z *zoho.Client, a *attio.Client, store state.StateStore, lowStockThreshold int, forceFullSync bool) *Runner {
	return &Runner{
		zoho:              z,
		attio:             a,
		store:             store,
		lowStockThreshold: lowStockThreshold,
		forceFullSync:     forceFullSync,
	}
}

func (r *Runner) Run() (*SyncSummary, error) {
	start := time.Now()
	log.Println("Starting sync run...")
	summary := &SyncSummary{}

	// 1. Fetch sales orders from Zoho.
	orders, err := r.zoho.FetchSalesOrders()
	if err != nil {
		log.Printf("ERROR fetching sales orders: %v (continuing with %d orders)", err, len(orders))
	}
	log.Printf("Fetched %d sales orders from Zoho", len(orders))

	// 2. Fetch products from Zoho.
	products, err := r.zoho.FetchProducts()
	if err != nil {
		log.Printf("ERROR fetching products: %v (continuing with %d products)", err, len(products))
	}
	log.Printf("Fetched %d products from Zoho", len(products))

	// 2b. Fetch contacts from Zoho (for phone numbers and emails).
	contacts, err := r.zoho.FetchContacts()
	if err != nil {
		log.Printf("ERROR fetching contacts: %v (continuing with %d contacts)", err, len(contacts))
	}
	log.Printf("Fetched %d contacts from Zoho", len(contacts))

	// Build contact lookup by ID.
	contactByID := make(map[string]zoho.Contact, len(contacts))
	for _, ct := range contacts {
		contactByID[ct.ID] = ct
	}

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

	productRecordIDs, productsUpserted, productsSkipped, productErrors := r.syncProductCatalog(products)

	// 5. Upsert each customer signal into Attio.
	// Track status transitions and stock signals to drive list enrollment + notes.
	var upsertErrors, skipped, upserted int
	for _, sig := range customerSignals {
		latestOrder := latestOrderByCustomer[sig.ZohoCustomerID]

		// Resolve stock signal for this customer's last purchased product.
		var lastStockSignal string
		for _, o := range orders {
			if o.ContactID == sig.ZohoCustomerID && len(o.LineItems) > 0 {
				if s, ok := stockSignalsByProduct[o.LineItems[0].ProductID]; ok {
					lastStockSignal = s
				}
			}
		}

		// Resolve contact details (phone, email) from Zoho contacts.
		ct := contactByID[sig.ZohoCustomerID]
		customerName := firstNonBlank(sig.ContactName, ct.Name, latestOrder.ContactName, "Zoho customer "+sig.ZohoCustomerID)
		customerEmail := firstNonBlank(ct.Email, latestOrder.CustomerEmail)
		customerPhone := firstNonBlank(ct.Phone, latestOrder.CustomerPhone)
		lastProductName, lastProduct, hasLastProduct := resolveLastProduct(sig.LastProductBought, latestOrder, productByID, productByName)

		// Add a timestamp so Attio workflows can filter on recency.
		data := map[string]interface{}{
			"zoho_customer_id":         sig.ZohoCustomerID,
			"name":                     customerName,
			"phone":                    customerPhone,
			"email":                    customerEmail,
			"last_purchase_date":       sig.LastPurchaseDate.Format("2006-01-02"),
			"days_since_last_purchase": sig.DaysSinceLastPurch,
			"purchase_count":           sig.PurchaseCount,
			"total_spent":              roundCurrency(sig.TotalSpent),
			"average_order_value":      roundCurrency(sig.AverageOrderValue),
			"customer_status":          sig.CustomerStatus,
			"last_product_bought":      lastProductName,
			"last_stock_signal":        lastStockSignal,
			"last_signal_at":           time.Now().Format(time.RFC3339),
		}
		if hasLastProduct {
			data["last_product_zoho_id"] = lastProduct.ID
		}

		// Delta check: skip if nothing material changed.
		// Exclude last_signal_at from hash — it changes every run.
		hash := hashRecord(data)
		prevHash, _ := r.store.GetRecordHash(sig.ZohoCustomerID)
		if !r.forceFullSync && hash == prevHash {
			skipped++
			continue
		}

		// Load previous status to detect transitions.
		prevStatus, _ := r.store.GetCustomerStatus(sig.ZohoCustomerID)

		productLinkComplete := true
		if hasLastProduct {
			productLinkComplete = false
			productRecordID, err := r.ensureProductRecordID(lastProduct, productRecordIDs)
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

		// Back-in-stock: customer bought a product that just came back in stock.
		for _, o := range orders {
			if o.ContactID != sig.ZohoCustomerID {
				continue
			}
			for _, li := range o.LineItems {
				if productName, ok := backInStockProducts[li.ProductID]; ok {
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
			}
		}

		if profile, ok := purchaseProfiles[sig.ZohoCustomerID]; ok {
			note := formatPurchaseProfileNote(profile)
			noteHash := hashString(note)
			noteKey := "customer_profile_note:" + sig.ZohoCustomerID
			prevNoteHash, _ := r.store.GetRecordHash(noteKey)
			if noteHash != prevNoteHash {
				if err := r.attio.CreateNote("customers", recordID, "Zoho Purchase Profile", note); err != nil {
					log.Printf("WARNING: could not create purchase profile note for %s: %v", sig.ZohoCustomerID, err)
				} else if err := r.store.SetRecordHash(noteKey, noteHash); err != nil {
					log.Printf("WARNING: could not persist purchase profile hash for %s: %v", sig.ZohoCustomerID, err)
				}
			}
		}

		// Persist hash and status after all writes succeed.
		if productLinkComplete {
			if err := r.store.SetRecordHash(sig.ZohoCustomerID, hash); err != nil {
				log.Printf("WARNING: could not persist record hash for %s: %v", sig.ZohoCustomerID, err)
			}
		} else {
			log.Printf("WARNING: product link incomplete for customer %s; leaving hash stale so the link is retried", sig.ZohoCustomerID)
		}
		if err := r.store.SetCustomerStatus(sig.ZohoCustomerID, sig.CustomerStatus); err != nil {
			log.Printf("WARNING: could not persist customer status for %s: %v", sig.ZohoCustomerID, err)
		}
		upserted++
	}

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

func (r *Runner) syncProductCatalog(products []zoho.Product) (map[string]string, int, int, int) {
	recordIDs := make(map[string]string)
	var upserted, skipped, errors int

	for i, p := range products {
		if p.ID == "" {
			continue
		}

		data := productAttioData(p)
		hash := hashData(data, productHashKeys())
		prevHash, _ := r.store.GetRecordHash("product:" + p.ID)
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

func (r *Runner) ensureProductRecordID(product zoho.Product, recordIDs map[string]string) (string, error) {
	if product.ID == "" {
		return "", nil
	}
	if recordID, ok := recordIDs[product.ID]; ok {
		return recordID, nil
	}

	data := productAttioData(product)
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

func productAttioData(p zoho.Product) map[string]interface{} {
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
	}
}

func productHashKeys() []string {
	return []string{
		"zoho_product_id", "name", "title", "model", "category", "brand",
		"imei_serial_number", "sku", "status", "rate", "price", "price_4",
		"stock", "stock_2", "stock_on_hand",
	}
}

// hashRecord produces a stable hash of the record values so we can
// detect whether anything changed since the last sync.
// Excludes last_signal_at since that changes every run.
func hashRecord(data map[string]interface{}) string {
	return hashData(data, []string{
		"zoho_customer_id", "name", "phone", "email",
		"last_purchase_date", "days_since_last_purchase",
		"purchase_count", "total_spent", "average_order_value",
		"customer_status", "last_product_bought", "last_product_zoho_id",
		"last_stock_signal",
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
	TotalSpent          float64
	AverageOrderValue   float64
	LastPurchaseDate    time.Time
	LastProductName     string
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

			key := firstNonBlank(li.ProductID, normalizeProductName(name))
			stat, ok := acc.products[key]
			if !ok {
				stat = &productPurchase{Name: name}
				acc.products[key] = stat
			}
			stat.Orders++
			stat.Quantity += li.Quantity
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

		for _, stat := range acc.products {
			acc.profile.TopProducts = append(acc.profile.TopProducts, *stat)
		}
		sort.Slice(acc.profile.TopProducts, func(i, j int) bool {
			if acc.profile.TopProducts[i].Spend == acc.profile.TopProducts[j].Spend {
				return acc.profile.TopProducts[i].Quantity > acc.profile.TopProducts[j].Quantity
			}
			return acc.profile.TopProducts[i].Spend > acc.profile.TopProducts[j].Spend
		})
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

func formatPurchaseProfileNote(profile purchaseProfile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Purchase profile from Zoho Books\n\n")
	fmt.Fprintf(&b, "Summary\n")
	fmt.Fprintf(&b, "- Paid orders: %d\n", profile.OrderCount)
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
