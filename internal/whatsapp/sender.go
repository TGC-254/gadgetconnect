package whatsapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"gadgetconnect/internal/customers"
)

const twilioAPIBase = "https://api.twilio.com/2010-04-01"

type WhatsAppSender interface {
	SendWhatsApp(ctx context.Context, msg WhatsAppMessage) (*SendResult, error)
}

type WhatsAppMessage struct {
	To                string
	Body              string
	MediaURL          string
	TemplateID        string
	Variables         map[string]string
	StatusCallbackURL string
}

type SendResult struct {
	Provider     string
	MessageSID   string
	Status       string
	To           string
	ErrorMessage string
}

type TwilioSender struct {
	httpClient   *http.Client
	apiBase      string
	accountSID   string
	authToken    string
	whatsappFrom string
}

type TwilioSenderConfig struct {
	AccountSID   string
	AuthToken    string
	WhatsAppFrom string
	APIBase      string
	HTTPClient   *http.Client
}

func NewTwilioSender(cfg TwilioSenderConfig) (*TwilioSender, error) {
	accountSID := strings.TrimSpace(cfg.AccountSID)
	authToken := strings.TrimSpace(cfg.AuthToken)
	from := strings.TrimSpace(cfg.WhatsAppFrom)
	if accountSID == "" {
		return nil, fmt.Errorf("twilio account sid is required")
	}
	if authToken == "" {
		return nil, fmt.Errorf("twilio auth token is required")
	}
	if from == "" {
		return nil, fmt.Errorf("twilio whatsapp sender is required")
	}
	if !strings.HasPrefix(strings.ToLower(from), "whatsapp:") {
		normalized, err := customers.ToTwilioWhatsAppAddress(from)
		if err != nil {
			return nil, fmt.Errorf("twilio whatsapp sender is invalid: %w", err)
		}
		from = normalized
	}

	apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/")
	if apiBase == "" {
		apiBase = twilioAPIBase
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &TwilioSender{
		httpClient:   httpClient,
		apiBase:      apiBase,
		accountSID:   accountSID,
		authToken:    authToken,
		whatsappFrom: from,
	}, nil
}

func (s *TwilioSender) SendWhatsApp(ctx context.Context, msg WhatsAppMessage) (*SendResult, error) {
	if s == nil {
		return nil, fmt.Errorf("whatsapp sender is not configured")
	}
	to, err := customers.ToTwilioWhatsAppAddress(msg.To)
	if err != nil {
		return nil, fmt.Errorf("recipient WhatsApp number is invalid: %w", err)
	}
	body := strings.TrimSpace(msg.Body)
	contentSID, contentVariables := s.contentTemplate(msg)
	if body == "" && contentSID == "" {
		return nil, fmt.Errorf("message body or twilio content sid is required")
	}

	form := url.Values{
		"From": {s.whatsappFrom},
		"To":   {to},
	}
	if contentSID != "" {
		form.Set("ContentSid", contentSID)
		if len(contentVariables) > 0 {
			encoded, err := json.Marshal(contentVariables)
			if err != nil {
				return nil, fmt.Errorf("marshalling twilio content variables: %w", err)
			}
			form.Set("ContentVariables", string(encoded))
		}
	} else {
		form.Set("Body", body)
		if mediaURL := strings.TrimSpace(msg.MediaURL); mediaURL != "" && ValidMediaURL(mediaURL) {
			form.Set("MediaUrl", mediaURL)
		}
	}
	if callback := strings.TrimSpace(msg.StatusCallbackURL); callback != "" {
		form.Set("StatusCallback", callback)
	}

	endpoint := fmt.Sprintf("%s/Accounts/%s/Messages.json", s.apiBase, url.PathEscape(s.accountSID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(s.accountSID, s.authToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("twilio request: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("twilio %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		SID    string `json:"sid"`
		Status string `json:"status"`
		To     string `json:"to"`
		Error  string `json:"error_message"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing twilio response: %w", err)
	}
	return &SendResult{
		Provider:     "twilio",
		MessageSID:   result.SID,
		Status:       result.Status,
		To:           result.To,
		ErrorMessage: result.Error,
	}, nil
}

func (s *TwilioSender) contentTemplate(msg WhatsAppMessage) (string, map[string]string) {
	if contentSID := strings.TrimSpace(msg.TemplateID); contentSID != "" {
		return contentSID, cleanContentVariables(msg.Variables)
	}
	return "", nil
}

func cleanContentVariables(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	cleaned := make(map[string]string, len(values))
	for key, value := range values {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		cleaned[key] = strings.TrimSpace(value)
	}
	if len(cleaned) == 0 {
		return nil
	}
	return cleaned
}

func ValidMediaURL(value string) bool {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicIP(ip) {
		return false
	}

	ext := strings.ToLower(path.Ext(u.Path))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	default:
		return false
	}
}

func isPublicIP(ip net.IP) bool {
	return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified()
}
