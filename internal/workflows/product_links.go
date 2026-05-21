package workflows

import (
	"net/url"
	"strings"
)

type ProductLinkResolver interface {
	CategoryLink(category string) string
}

type WebsiteProductLinkResolver struct {
	BaseURL string
}

func NewWebsiteProductLinkResolver(baseURL string) WebsiteProductLinkResolver {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://gadgetconnect.co.ke"
	}
	return WebsiteProductLinkResolver{BaseURL: baseURL}
}

func (r WebsiteProductLinkResolver) CategoryLink(category string) string {
	category = CanonicalCategory(category)
	if category == "" {
		category = "accessories"
	}
	query := url.Values{"s": {category}}
	return r.BaseURL + "/?" + query.Encode()
}

func CanonicalCategory(value string) string {
	normalized := normalizeText(value)
	switch {
	case strings.Contains(normalized, "screen protector") || strings.Contains(normalized, "protector"):
		return "screen protector"
	case strings.Contains(normalized, "charger") || strings.Contains(normalized, "charging") || strings.Contains(normalized, "type c") || strings.Contains(normalized, "type-c"):
		return "charger"
	case strings.Contains(normalized, "case") || strings.Contains(normalized, "cover"):
		return "case"
	case strings.Contains(normalized, "earbud") || strings.Contains(normalized, "airpod") || strings.Contains(normalized, "headphone"):
		return "earbuds"
	case strings.Contains(normalized, "iphone"):
		return "iphone"
	case strings.Contains(normalized, "macbook") || strings.Contains(normalized, "mac book") || strings.Contains(normalized, "mac"):
		return "mac"
	case strings.Contains(normalized, "laptop"):
		return "laptop"
	case strings.Contains(normalized, "samsung"):
		return "samsung"
	case strings.Contains(normalized, "accessor"):
		return "accessories"
	case strings.Contains(normalized, "phone"):
		return "phone"
	default:
		return ""
	}
}
