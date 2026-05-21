package workflows

import "testing"

func TestClassifyReply(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		want     ReplyIntentType
		category string
	}{
		{name: "opt out", body: "stop", want: IntentOptOut},
		{name: "product charger", body: "I need a charger", want: IntentProductCategoryRequest, category: "charger"},
		{name: "product iphone", body: "how much is iPhone 13", want: IntentProductCategoryRequest, category: "iphone"},
		{name: "product mac", body: "I would like to buy a Mac", want: IntentProductCategoryRequest, category: "mac"},
		{name: "generic buying intent", body: "I would like to buy something", want: IntentBuyingIntent},
		{name: "support", body: "my phone is not working", want: IntentSupportIssue},
		{name: "unknown", body: "random text", want: IntentUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyReply(tt.body)
			if got.Type != tt.want || got.Category != tt.category {
				t.Fatalf("ClassifyReply(%q) = %+v, want %s/%q", tt.body, got, tt.want, tt.category)
			}
		})
	}
}
