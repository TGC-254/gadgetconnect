package twilio

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const apiBase = "https://api.twilio.com/2010-04-01"

type Client struct {
	httpClient   *http.Client
	accountSID   string
	authToken    string
	whatsappFrom string
}

type Config struct {
	AccountSID   string
	AuthToken    string
	WhatsAppFrom string
}

type Message struct {
	To             string
	Body           string
	StatusCallback string
}

type MessageResponse struct {
	SID    string `json:"sid"`
	Status string `json:"status"`
	To     string `json:"to"`
	From   string `json:"from"`
	Body   string `json:"body"`
}

func NewClient(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.AccountSID) == "" {
		return nil, fmt.Errorf("twilio account sid is required")
	}
	if strings.TrimSpace(cfg.AuthToken) == "" {
		return nil, fmt.Errorf("twilio auth token is required")
	}
	from := NormalizeWhatsAppAddress(cfg.WhatsAppFrom)
	if from == "" {
		return nil, fmt.Errorf("twilio whatsapp sender is required")
	}
	return &Client{
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		accountSID:   strings.TrimSpace(cfg.AccountSID),
		authToken:    strings.TrimSpace(cfg.AuthToken),
		whatsappFrom: from,
	}, nil
}

func (c *Client) SendWhatsApp(ctx context.Context, msg Message) (*MessageResponse, error) {
	to := NormalizeWhatsAppAddress(msg.To)
	if to == "" {
		return nil, fmt.Errorf("recipient WhatsApp number is required")
	}
	if strings.TrimSpace(msg.Body) == "" {
		return nil, fmt.Errorf("message body is required")
	}

	form := url.Values{
		"To":   {to},
		"From": {c.whatsappFrom},
		"Body": {strings.TrimSpace(msg.Body)},
	}
	if strings.TrimSpace(msg.StatusCallback) != "" {
		form.Set("StatusCallback", strings.TrimSpace(msg.StatusCallback))
	}

	endpoint := fmt.Sprintf("%s/Accounts/%s/Messages.json", apiBase, c.accountSID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(c.accountSID, c.authToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("twilio request: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("twilio %d: %s", resp.StatusCode, string(respBody))
	}

	var result MessageResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing twilio response: %w", err)
	}
	return &result, nil
}

func NormalizeWhatsAppAddress(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(value), "whatsapp:") {
		number := strings.TrimSpace(value[len("whatsapp:"):])
		if number == "" {
			return ""
		}
		if strings.HasPrefix(number, "+") {
			return "whatsapp:" + number
		}
		digits := digitsOnly(number)
		if digits == "" {
			return ""
		}
		return "whatsapp:+" + digits
	}
	if strings.HasPrefix(value, "+") {
		if digitsOnly(value) == "" {
			return ""
		}
		return "whatsapp:" + value
	}
	digits := digitsOnly(value)
	if digits == "" {
		return ""
	}
	return "whatsapp:+" + digits
}

func PhoneDigits(value string) string {
	return digitsOnly(strings.TrimPrefix(strings.TrimSpace(value), "whatsapp:"))
}

func ValidateWebhookSignature(authToken, signature, requestURL string, params url.Values) bool {
	authToken = strings.TrimSpace(authToken)
	signature = strings.TrimSpace(signature)
	requestURL = strings.TrimSpace(requestURL)
	if authToken == "" || signature == "" || requestURL == "" {
		return false
	}

	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var payload strings.Builder
	payload.WriteString(requestURL)
	for _, key := range keys {
		values := append([]string(nil), params[key]...)
		sort.Strings(values)
		for _, value := range values {
			payload.WriteString(key)
			payload.WriteString(value)
		}
	}

	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(payload.String()))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

func digitsOnly(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
