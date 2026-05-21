package whatsapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTwilioSenderSendsExpectedFormPayload(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotForm url.Values

	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		gotForm, err = url.ParseQuery(string(body))
		if err != nil {
			t.Fatal(err)
		}
		respBody, _ := json.Marshal(map[string]string{
			"sid":    "SM123",
			"status": "queued",
			"to":     gotForm.Get("To"),
		})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(respBody)),
		}, nil
	})}

	sender, err := NewTwilioSender(TwilioSenderConfig{
		AccountSID:   "AC123",
		AuthToken:    "secret",
		WhatsAppFrom: "whatsapp:+14155238886",
		APIBase:      "https://twilio.test",
		HTTPClient:   httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}

	result, err := sender.SendWhatsApp(context.Background(), WhatsAppMessage{
		To:                "+254712345678",
		Body:              "hello",
		MediaURL:          "https://cdn.example.com/product.jpg",
		StatusCallbackURL: "https://example.com/webhooks/twilio/whatsapp-status",
	})
	if err != nil {
		t.Fatal(err)
	}

	if gotPath != "/Accounts/AC123/Messages.json" {
		t.Fatalf("path = %q", gotPath)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("AC123:secret"))
	if gotAuth != wantAuth {
		t.Fatalf("Authorization = %q, want %q", gotAuth, wantAuth)
	}
	if gotForm.Get("From") != "whatsapp:+14155238886" {
		t.Fatalf("From = %q", gotForm.Get("From"))
	}
	if gotForm.Get("To") != "whatsapp:+254712345678" {
		t.Fatalf("To = %q", gotForm.Get("To"))
	}
	if gotForm.Get("Body") != "hello" {
		t.Fatalf("Body = %q", gotForm.Get("Body"))
	}
	if gotForm.Get("MediaUrl") != "https://cdn.example.com/product.jpg" {
		t.Fatalf("MediaUrl = %q", gotForm.Get("MediaUrl"))
	}
	if result.MessageSID != "SM123" || result.Status != "queued" {
		t.Fatalf("result = %+v", result)
	}
}

func TestTwilioSenderSendsContentTemplatePayload(t *testing.T) {
	var gotForm url.Values
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		gotForm, err = url.ParseQuery(string(body))
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{
			StatusCode: http.StatusCreated,
			Body:       io.NopCloser(strings.NewReader(`{"sid":"MM123","status":"queued","to":"whatsapp:+254712345678"}`)),
		}, nil
	})}

	sender, err := NewTwilioSender(TwilioSenderConfig{
		AccountSID:   "AC123",
		AuthToken:    "secret",
		WhatsAppFrom: "whatsapp:+14155238886",
		APIBase:      "https://twilio.test",
		HTTPClient:   httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}

	result, err := sender.SendWhatsApp(context.Background(), WhatsAppMessage{
		To:         "+254712345678",
		TemplateID: "HXb5b62575e6e4ff6129ad7c8efe1f983e",
		Variables: map[string]string{
			"1": "12/1",
			"2": "3pm",
		},
		StatusCallbackURL: "https://example.com/webhooks/twilio/whatsapp-status",
	})
	if err != nil {
		t.Fatal(err)
	}

	if gotForm.Get("ContentSid") != "HXb5b62575e6e4ff6129ad7c8efe1f983e" {
		t.Fatalf("ContentSid = %q", gotForm.Get("ContentSid"))
	}
	if gotForm.Get("Body") != "" {
		t.Fatalf("Body = %q, want omitted for content template", gotForm.Get("Body"))
	}
	var variables map[string]string
	if err := json.Unmarshal([]byte(gotForm.Get("ContentVariables")), &variables); err != nil {
		t.Fatal(err)
	}
	if variables["1"] != "12/1" || variables["2"] != "3pm" {
		t.Fatalf("ContentVariables = %+v", variables)
	}
	if gotForm.Get("StatusCallback") != "https://example.com/webhooks/twilio/whatsapp-status" {
		t.Fatalf("StatusCallback = %q", gotForm.Get("StatusCallback"))
	}
	if result.MessageSID != "MM123" || result.Status != "queued" {
		t.Fatalf("result = %+v", result)
	}
}

func TestTwilioSenderSkipsInvalidMediaURL(t *testing.T) {
	var gotForm url.Values
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		gotForm, err = url.ParseQuery(string(body))
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"sid":"SM123","status":"queued"}`)),
		}, nil
	})}

	sender, err := NewTwilioSender(TwilioSenderConfig{
		AccountSID:   "AC123",
		AuthToken:    "secret",
		WhatsAppFrom: "whatsapp:+14155238886",
		APIBase:      "https://twilio.test",
		HTTPClient:   httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sender.SendWhatsApp(context.Background(), WhatsAppMessage{
		To:       "+254712345678",
		Body:     "hello",
		MediaURL: "/tmp/local.jpg",
	}); err != nil {
		t.Fatal(err)
	}
	if gotForm.Get("MediaUrl") != "" {
		t.Fatalf("MediaUrl = %q, want skipped", gotForm.Get("MediaUrl"))
	}
}
