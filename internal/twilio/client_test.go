package twilio

import "testing"

func TestNormalizeWhatsAppAddress(t *testing.T) {
	tests := map[string]string{
		"254711000000":           "whatsapp:+254711000000",
		"+254711000000":          "whatsapp:+254711000000",
		"whatsapp:+254711000000": "whatsapp:+254711000000",
	}

	for input, want := range tests {
		if got := NormalizeWhatsAppAddress(input); got != want {
			t.Fatalf("NormalizeWhatsAppAddress(%q) = %q, want %q", input, got, want)
		}
	}
}
