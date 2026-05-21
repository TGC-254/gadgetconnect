package workflows

import (
	"strings"
	"unicode"
)

type ReplyIntentType string

const (
	IntentOptOut                 ReplyIntentType = "OptOut"
	IntentBuyingIntent           ReplyIntentType = "BuyingIntent"
	IntentSupportIssue           ReplyIntentType = "SupportIssue"
	IntentProductCategoryRequest ReplyIntentType = "ProductCategoryRequest"
	IntentUnknown                ReplyIntentType = "Unknown"
)

type ReplyIntent struct {
	Type     ReplyIntentType
	Category string
}

func ClassifyReply(body string) ReplyIntent {
	normalized := normalizeText(body)
	if normalized == "" {
		return ReplyIntent{Type: IntentUnknown}
	}

	if containsAny(normalized,
		"stop",
		"unsubscribe",
		"do not message",
		"dont message",
		"don't message",
		"not interested",
		"acha",
		"sitaki",
		"niko sawa",
		"no thanks",
	) {
		return ReplyIntent{Type: IntentOptOut}
	}

	if containsAny(normalized,
		"not working",
		"charging issue",
		"problem",
		"issue",
		"broken",
		"repair",
		"warranty",
		"battery",
	) {
		return ReplyIntent{Type: IntentSupportIssue}
	}

	category := CanonicalCategory(normalized)
	if category != "" {
		return ReplyIntent{Type: IntentProductCategoryRequest, Category: category}
	}

	if containsAny(normalized,
		"yes",
		"send",
		"interested",
		"available",
		"how much",
		"price",
		"buy",
		"purchase",
		"order",
		"do you have",
		"i need",
		"i would like",
		"nataka",
	) {
		return ReplyIntent{Type: IntentBuyingIntent}
	}

	return ReplyIntent{Type: IntentUnknown}
}

func normalizeText(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var b strings.Builder
	lastSpace := false
	for _, r := range value {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastSpace = false
		case r == '\'':
			continue
		default:
			if !lastSpace {
				b.WriteRune(' ')
				lastSpace = true
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, normalizeText(needle)) {
			return true
		}
	}
	return false
}
