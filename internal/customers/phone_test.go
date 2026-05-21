package customers

import "testing"

func TestNormalizePhoneKenyaFirst(t *testing.T) {
	tests := map[string]string{
		"0712345678":                "+254712345678",
		"0112345678":                "+254112345678",
		"254712345678":              "+254712345678",
		"+254712345678":             "+254712345678",
		"whatsapp:+254712345678":    "+254712345678",
		"(0712) 345-678":            "+254712345678",
		"whatsapp: +254 712 345678": "+254712345678",
	}

	for input, want := range tests {
		got, err := NormalizePhone(input)
		if err != nil {
			t.Fatalf("NormalizePhone(%q) returned error: %v", input, err)
		}
		if got != want {
			t.Fatalf("NormalizePhone(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizePhoneRejectsInvalidValues(t *testing.T) {
	for _, input := range []string{"", "abc", "712345678", "07123", "+012345678", "http://example.com"} {
		if got, err := NormalizePhone(input); err == nil {
			t.Fatalf("NormalizePhone(%q) = %q, want error", input, got)
		}
	}
}
