package sync

import (
	"testing"
	"time"

	"gadgetconnect/internal/zoho"
)

func TestPhonesByCustomerUsesNewestNonBlankSource(t *testing.T) {
	oldDate := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newDate := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	newestDate := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

	phones := phonesByCustomer(
		[]zoho.SalesOrder{
			{ContactID: "cust_1", CustomerPhone: "", CreatedTime: newestDate},
			{ContactID: "cust_1", CustomerPhone: "0711000000", CreatedTime: oldDate},
			{ContactID: "cust_2", CustomerPhone: "0722000000", CreatedTime: oldDate},
		},
		[]zoho.PhoneRecord{
			{CustomerID: "cust_1", Phone: "0733000000", CreatedAt: newDate},
			{CustomerID: "cust_2", Phone: "0744000000", CreatedAt: newestDate},
		},
	)

	if got := phones["cust_1"]; got != "0733000000" {
		t.Fatalf("cust_1 phone = %q, want newest nonblank fallback", got)
	}
	if got := phones["cust_2"]; got != "0744000000" {
		t.Fatalf("cust_2 phone = %q, want newest phone record", got)
	}
}
