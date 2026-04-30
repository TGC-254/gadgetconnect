package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const graphAPIBase = "https://graph.facebook.com"

type Client struct {
	httpClient    *http.Client
	accessToken   string
	phoneNumberID string
	apiVersion    string
}

type Config struct {
	AccessToken   string
	PhoneNumberID string
	APIVersion    string
}

type TemplateMessage struct {
	To             string
	TemplateName   string
	LanguageCode   string
	BodyParameters []string
}

type SendResponse struct {
	MessagingProduct string `json:"messaging_product"`
	Contacts         []struct {
		Input string `json:"input"`
		WAID  string `json:"wa_id"`
	} `json:"contacts"`
	Messages []struct {
		ID            string `json:"id"`
		MessageStatus string `json:"message_status"`
	} `json:"messages"`
}

func NewClient(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.AccessToken) == "" {
		return nil, fmt.Errorf("whatsapp access token is required")
	}
	if strings.TrimSpace(cfg.PhoneNumberID) == "" {
		return nil, fmt.Errorf("whatsapp phone number id is required")
	}
	apiVersion := strings.TrimSpace(cfg.APIVersion)
	if apiVersion == "" {
		apiVersion = "v25.0"
	}
	return &Client{
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		accessToken:   cfg.AccessToken,
		phoneNumberID: cfg.PhoneNumberID,
		apiVersion:    apiVersion,
	}, nil
}

func (c *Client) SendTemplate(ctx context.Context, msg TemplateMessage) (*SendResponse, error) {
	to := NormalizePhone(msg.To)
	if to == "" {
		return nil, fmt.Errorf("recipient WhatsApp number is required")
	}
	if strings.TrimSpace(msg.TemplateName) == "" {
		return nil, fmt.Errorf("whatsapp template name is required")
	}
	languageCode := strings.TrimSpace(msg.LanguageCode)
	if languageCode == "" {
		languageCode = "en"
	}

	template := map[string]interface{}{
		"name": strings.TrimSpace(msg.TemplateName),
		"language": map[string]interface{}{
			"code": languageCode,
		},
	}
	if len(msg.BodyParameters) > 0 {
		params := make([]map[string]string, 0, len(msg.BodyParameters))
		for _, value := range msg.BodyParameters {
			params = append(params, map[string]string{
				"type": "text",
				"text": value,
			})
		}
		template["components"] = []map[string]interface{}{
			{
				"type":       "body",
				"parameters": params,
			},
		}
	}

	payload := map[string]interface{}{
		"messaging_product": "whatsapp",
		"recipient_type":    "individual",
		"to":                to,
		"type":              "template",
		"template":          template,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshalling whatsapp payload: %w", err)
	}

	endpoint := fmt.Sprintf("%s/%s/%s/messages", graphAPIBase, c.apiVersion, c.phoneNumberID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("whatsapp request: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("whatsapp %d: %s", resp.StatusCode, string(respBody))
	}

	var result SendResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing whatsapp response: %w", err)
	}
	return &result, nil
}

func NormalizePhone(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
