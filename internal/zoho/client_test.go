package zoho

import (
	"errors"
	"testing"
	"time"
)

func TestAPIErrorMatchesDailyRateLimit(t *testing.T) {
	err := newAPIError("/invoices", 429, []byte(`{"code":45,"message":"The API call for this organization has exceeded the maximum call rate limit of 10000"}`))

	if !errors.Is(err, ErrDailyRateLimit) {
		t.Fatalf("expected code 45 429 to match ErrDailyRateLimit")
	}
}

func TestRetryAfterParsesSeconds(t *testing.T) {
	got := retryAfter("120", 60*time.Second)

	if got != 120*time.Second {
		t.Fatalf("retryAfter() = %s, want 120s", got)
	}
}
