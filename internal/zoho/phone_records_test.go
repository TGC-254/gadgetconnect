package zoho

import "testing"

func TestInvoiceContactDetailsFallsBackToBillingAndShippingPhones(t *testing.T) {
	_, billingPhone := invoiceContactDetails(invoiceRaw{
		BillingAddress:  addressRaw{Phone: "0711000000"},
		ShippingAddress: addressRaw{Phone: "0722000000"},
	})
	if billingPhone != "0711000000" {
		t.Fatalf("billing fallback phone = %q, want 0711000000", billingPhone)
	}

	_, shippingPhone := invoiceContactDetails(invoiceRaw{
		ShippingAddress: addressRaw{Phone: "0722000000"},
	})
	if shippingPhone != "0722000000" {
		t.Fatalf("shipping fallback phone = %q, want 0722000000", shippingPhone)
	}
}

func TestSalesOrderPhoneFallsBackToAddressAndContactPersonPhones(t *testing.T) {
	if got := salesOrderPhone(salesOrderPhoneRaw{
		BillingAddress:  addressRaw{Phone: "0711000000"},
		ShippingAddress: addressRaw{Phone: "0722000000"},
	}); got != "0711000000" {
		t.Fatalf("billing sales order phone = %q, want 0711000000", got)
	}

	if got := salesOrderPhone(salesOrderPhoneRaw{
		ContactPersonsAssociated: []contactPersonRaw{{Mobile: "0733000000"}},
	}); got != "0733000000" {
		t.Fatalf("contact person sales order phone = %q, want 0733000000", got)
	}
}
