package signals

import (
	"math"
	"sort"
	"time"

	"gadgetconnect/internal/zoho"
)

type CustomerSignal struct {
	ZohoCustomerID     string
	ContactName        string
	LastPurchaseDate   time.Time
	DaysSinceLastPurch int
	PurchaseCount      int
	TotalSpent         float64
	AverageOrderValue  float64
	LastProductBought  string
	CustomerStatus     string
}

// ComputeCustomerSignals aggregates sales orders by contact and produces
// one signal per unique contact.
func ComputeCustomerSignals(orders []zoho.SalesOrder) []CustomerSignal {
	type accumulator struct {
		contactName      string
		orders           []zoho.SalesOrder
	}

	byContact := make(map[string]*accumulator)

	for _, o := range orders {
		if o.ContactID == "" {
			continue
		}
		acc, ok := byContact[o.ContactID]
		if !ok {
			acc = &accumulator{contactName: o.ContactName}
			byContact[o.ContactID] = acc
		}
		acc.orders = append(acc.orders, o)
	}

	signals := make([]CustomerSignal, 0, len(byContact))

	for contactID, acc := range byContact {
		// Sort orders by date ascending so we can grab the last one.
		sort.Slice(acc.orders, func(i, j int) bool {
			return acc.orders[i].CreatedTime.Before(acc.orders[j].CreatedTime)
		})

		var totalSpent float64
		for _, o := range acc.orders {
			totalSpent += o.GrandTotal
		}

		lastOrder := acc.orders[len(acc.orders)-1]

		var lastProduct string
		if len(lastOrder.LineItems) > 0 {
			lastProduct = lastOrder.LineItems[0].ProductName
		}

		daysSince := int(math.Floor(time.Since(lastOrder.CreatedTime).Hours() / 24))

		sig := CustomerSignal{
			ZohoCustomerID:     contactID,
			ContactName:        acc.contactName,
			LastPurchaseDate:   lastOrder.CreatedTime,
			DaysSinceLastPurch: daysSince,
			PurchaseCount:      len(acc.orders),
			TotalSpent:         totalSpent,
			AverageOrderValue:  totalSpent / float64(len(acc.orders)),
			LastProductBought:  lastProduct,
			CustomerStatus:     classifyStatus(daysSince),
		}

		signals = append(signals, sig)
	}

	return signals
}

func classifyStatus(daysSince int) string {
	switch {
	case daysSince <= 30:
		return "Active"
	case daysSince <= 60:
		return "Warm"
	case daysSince <= 90:
		return "At Risk"
	default:
		return "Lapsed"
	}
}
