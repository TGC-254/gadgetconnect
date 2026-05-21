package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/state"
	"gadgetconnect/internal/sync"
	"gadgetconnect/internal/twilio"
	"gadgetconnect/internal/web"
	"gadgetconnect/internal/zoho"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)

	cfg := loadConfig()

	store, err := state.NewStore(cfg.databaseURL, cfg.stateDBPath)
	if err != nil {
		log.Fatalf("Failed to open state store: %v", err)
	}
	defer store.Close()

	zohoClient, err := zoho.NewClient(
		cfg.zohoClientID,
		cfg.zohoClientSecret,
		cfg.zohoRefreshToken,
		cfg.zohoOrgID,
		store,
	)
	if err != nil {
		log.Fatalf("Failed to create Zoho client: %v", err)
	}

	attioClient, err := attio.NewClient(cfg.attioAPIKey)
	if err != nil {
		log.Fatalf("Failed to create Attio client: %v", err)
	}

	var twilioClient *twilio.Client
	if cfg.twilioAccountSID != "" || cfg.twilioAuthToken != "" || cfg.twilioWhatsAppFrom != "" {
		twilioClient, err = twilio.NewClient(twilio.Config{
			AccountSID:   cfg.twilioAccountSID,
			AuthToken:    cfg.twilioAuthToken,
			WhatsAppFrom: cfg.twilioWhatsAppFrom,
		})
		if err != nil {
			log.Fatalf("Failed to create Twilio client: %v", err)
		}
	} else {
		log.Println("Twilio client disabled: TWILIO_ACCOUNT_SID, TWILIO_AUTH_TOKEN, and TWILIO_WHATSAPP_FROM are not set")
	}

	if cfg.webAdminToken == "" {
		log.Println("WARNING: WEB_ADMIN_TOKEN is not set — POST /sync is unprotected and anyone can trigger syncs")
	}
	if cfg.attioWebhookSecret == "" {
		log.Println("WARNING: ATTIO_WEBHOOK_SECRET is not set — Attio webhook endpoints are unprotected")
	}
	if cfg.twilioWebhookAuthToken == "" {
		log.Println("WARNING: TWILIO_WEBHOOK_AUTH_TOKEN/TWILIO_AUTH_TOKEN is not set — /webhooks/twilio/whatsapp signature validation is disabled")
	}

	runner := sync.NewRunner(zohoClient, attioClient, store, cfg.lowStockThreshold, cfg.forceFullSync, 0)
	server := web.NewServer(runner, store, attioClient, twilioClient, zohoClient, web.Config{
		AdminToken:                     cfg.webAdminToken,
		AttioWebhookToken:              cfg.attioWebhookToken,
		AttioWebhookSecret:             cfg.attioWebhookSecret,
		CustomerActionObject:           cfg.customerActionObject,
		TwilioWebhookAuthToken:         cfg.twilioWebhookAuthToken,
		TwilioInboundWebhookSecret:     cfg.twilioInboundWebhookSecret,
		TwilioAccountSID:               cfg.twilioAccountSID,
		TwilioAuthToken:                cfg.twilioAuthToken,
		TwilioWhatsAppFrom:             cfg.twilioWhatsAppFrom,
		TwilioContentSID:               cfg.twilioContentSID,
		TwilioContentSIDs:              cfg.twilioContentSIDs,
		TwilioStatusCallbackURL:        cfg.twilioStatusCallbackURL,
		AppBaseURL:                     cfg.appBaseURL,
		WhatsAppDefaultCountryCode:     cfg.whatsappDefaultCountryCode,
		VapiAPIKey:                     cfg.vapiAPIKey,
		VapiWebhookSecret:              cfg.vapiWebhookSecret,
		VapiAssistantID:                cfg.vapiAssistantID,
		VapiPhoneNumberID:              cfg.vapiPhoneNumberID,
		VapiCustomerJoinTimeoutSeconds: cfg.vapiCustomerJoinTimeoutSeconds,
	})

	httpServer := &http.Server{
		Addr:              cfg.httpAddr,
		Handler:           server.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("Web server listening on %s", cfg.httpAddr)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Web server failed: %v", err)
	}
}

type config struct {
	httpAddr                       string
	zohoClientID                   string
	zohoClientSecret               string
	zohoRefreshToken               string
	zohoOrgID                      string
	attioAPIKey                    string
	attioWebhookSecret             string
	lowStockThreshold              int
	forceFullSync                  bool
	databaseURL                    string
	stateDBPath                    string
	webAdminToken                  string
	attioWebhookToken              string
	twilioAccountSID               string
	twilioAuthToken                string
	twilioWhatsAppFrom             string
	twilioContentSID               string
	twilioContentSIDs              map[string]string
	twilioWebhookAuthToken         string
	twilioInboundWebhookSecret     string
	twilioStatusCallbackURL        string
	appBaseURL                     string
	whatsappDefaultCountryCode     string
	customerActionObject           string
	vapiAPIKey                     string
	vapiWebhookSecret              string
	vapiAssistantID                string
	vapiPhoneNumberID              string
	vapiCustomerJoinTimeoutSeconds int
}

func loadConfig() config {
	return config{
		httpAddr:                       envHTTPAddr(),
		zohoClientID:                   requireEnv("ZOHO_CLIENT_ID"),
		zohoClientSecret:               requireEnv("ZOHO_CLIENT_SECRET"),
		zohoRefreshToken:               requireEnv("ZOHO_REFRESH_TOKEN"),
		zohoOrgID:                      os.Getenv("ZOHO_ORG_ID"),
		attioAPIKey:                    requireEnv("ATTIO_API_KEY"),
		attioWebhookSecret:             requireEnvAny("ATTIO_WEBHOOK_SECRET", "ATTIO_WEBHOOK_TOKEN"),
		lowStockThreshold:              envInt("LOW_STOCK_THRESHOLD", 10),
		forceFullSync:                  envBool("FORCE_FULL_SYNC", false),
		databaseURL:                    os.Getenv("DATABASE_URL"),
		stateDBPath:                    envDefault("STATE_DB_PATH", "./sync_state.db"),
		webAdminToken:                  os.Getenv("WEB_ADMIN_TOKEN"),
		attioWebhookToken:              envDefault("ATTIO_WEBHOOK_TOKEN", os.Getenv("ATTIO_WEBHOOK_SECRET")),
		twilioAccountSID:               requireEnv("TWILIO_ACCOUNT_SID"),
		twilioAuthToken:                requireEnv("TWILIO_AUTH_TOKEN"),
		twilioWhatsAppFrom:             requireEnv("TWILIO_WHATSAPP_FROM"),
		twilioContentSID:               os.Getenv("TWILIO_CONTENT_SID"),
		twilioContentSIDs:              envJSONMap("TWILIO_CONTENT_SIDS"),
		twilioWebhookAuthToken:         envDefault("TWILIO_WEBHOOK_AUTH_TOKEN", os.Getenv("TWILIO_AUTH_TOKEN")),
		twilioInboundWebhookSecret:     os.Getenv("TWILIO_INBOUND_WEBHOOK_SECRET"),
		twilioStatusCallbackURL:        os.Getenv("TWILIO_STATUS_CALLBACK_URL"),
		appBaseURL:                     requireEnv("APP_BASE_URL"),
		whatsappDefaultCountryCode:     envDefault("WHATSAPP_DEFAULT_COUNTRY_CODE", "KE"),
		customerActionObject:           envDefault("ATTIO_CUSTOMER_ACTION_OBJECT", "customers"),
		vapiAPIKey:                     os.Getenv("VAPI_API_KEY"),
		vapiWebhookSecret:              os.Getenv("VAPI_WEBHOOK_SECRET"),
		vapiAssistantID:                os.Getenv("VAPI_ASSISTANT_ID"),
		vapiPhoneNumberID:              os.Getenv("VAPI_PHONE_NUMBER_ID"),
		vapiCustomerJoinTimeoutSeconds: envInt("VAPI_CUSTOMER_JOIN_TIMEOUT_SECONDS", 60),
	}
}

func envJSONMap(key string) map[string]string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return nil
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(val), &values); err != nil {
		log.Fatalf("Invalid JSON object for %s: %v", key, err)
	}
	return values
}

func requireEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("Required environment variable %s is not set", key)
	}
	return val
}

func requireEnvAny(keys ...string) string {
	for _, key := range keys {
		if val := os.Getenv(key); val != "" {
			return val
		}
	}
	log.Fatalf("Required environment variable %s is not set", strings.Join(keys, " or "))
	return ""
}

func envDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func envHTTPAddr() string {
	if addr := os.Getenv("HTTP_ADDR"); addr != "" {
		return addr
	}
	port := envDefault("PORT", "8080")
	if strings.HasPrefix(port, ":") {
		return port
	}
	return ":" + port
}

func envInt(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	n, err := strconv.Atoi(val)
	if err != nil {
		log.Fatalf("Invalid integer for %s: %v", key, err)
	}
	return n
}

func envBool(key string, fallback bool) bool {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	b, err := strconv.ParseBool(val)
	if err != nil {
		log.Fatalf("Invalid boolean for %s: %v", key, err)
	}
	return b
}

func envCSV(key string, fallback []string) []string {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	parts := strings.Split(val, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			values = append(values, trimmed)
		}
	}
	if len(values) == 0 {
		return fallback
	}
	return values
}
