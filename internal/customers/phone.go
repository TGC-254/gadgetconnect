package customers

import (
	"fmt"
	"strings"
)

// NormalizePhone returns an E.164 phone number. The first pass is Kenya-first
// because Gadget Connect's customer data is mostly local.
func NormalizePhone(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("phone is empty")
	}

	if strings.HasPrefix(strings.ToLower(value), "whatsapp:") {
		value = strings.TrimSpace(value[len("whatsapp:"):])
	}

	cleaned := stripPhoneFormatting(value)
	if cleaned == "" || cleaned == "+" {
		return "", fmt.Errorf("phone is invalid")
	}

	switch {
	case strings.HasPrefix(cleaned, "+"):
		if !validE164(cleaned) {
			return "", fmt.Errorf("phone is invalid")
		}
		return cleaned, nil
	case strings.HasPrefix(cleaned, "07") && len(cleaned) == 10:
		return "+254" + cleaned[1:], nil
	case strings.HasPrefix(cleaned, "01") && len(cleaned) == 10:
		return "+254" + cleaned[1:], nil
	case strings.HasPrefix(cleaned, "254"):
		normalized := "+" + cleaned
		if !validE164(normalized) {
			return "", fmt.Errorf("phone is invalid")
		}
		return normalized, nil
	default:
		return "", fmt.Errorf("phone is invalid")
	}
}

func NormalizePhoneOrEmpty(value string) string {
	phone, err := NormalizePhone(value)
	if err != nil {
		return ""
	}
	return phone
}

func ToTwilioWhatsAppAddress(phone string) (string, error) {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return "", err
	}
	return "whatsapp:" + normalized, nil
}

func stripPhoneFormatting(value string) string {
	var b strings.Builder
	for i, r := range value {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '(' || r == ')':
			continue
		default:
			return ""
		}
	}
	return b.String()
}

func validE164(value string) bool {
	if !strings.HasPrefix(value, "+") {
		return false
	}
	digits := value[1:]
	if len(digits) < 8 || len(digits) > 15 {
		return false
	}
	if strings.HasPrefix(digits, "0") {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
