package main

import (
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
	"gadgetconnect/internal/whatsapp"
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

	var whatsappClient *whatsapp.Client
	if cfg.whatsappAccessToken != "" || cfg.whatsappPhoneNumberID != "" {
		whatsappClient, err = whatsapp.NewClient(whatsapp.Config{
			AccessToken:   cfg.whatsappAccessToken,
			PhoneNumberID: cfg.whatsappPhoneNumberID,
			APIVersion:    cfg.whatsappAPIVersion,
		})
		if err != nil {
			log.Fatalf("Failed to create WhatsApp client: %v", err)
		}
	} else {
		log.Println("WhatsApp client disabled: WHATSAPP_TOKEN/WHATSAPP_ACCESS_TOKEN and WHATSAPP_PHONE_NUMBER_ID are not set")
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
	if cfg.attioWebhookToken == "" {
		log.Println("WARNING: ATTIO_WEBHOOK_TOKEN is not set — Attio webhook endpoints are unprotected")
	}
	if cfg.twilioWebhookAuthToken == "" {
		log.Println("WARNING: TWILIO_WEBHOOK_AUTH_TOKEN/TWILIO_AUTH_TOKEN is not set — /webhooks/twilio/whatsapp signature validation is disabled")
	}

	runner := sync.NewRunner(zohoClient, attioClient, store, cfg.lowStockThreshold, cfg.forceFullSync)
	server := web.NewServer(runner, store, attioClient, whatsappClient, twilioClient, zohoClient, web.Config{
		AdminToken:               cfg.webAdminToken,
		AttioWebhookToken:        cfg.attioWebhookToken,
		WhatsAppVerifyToken:      cfg.whatsappVerifyToken,
		DefaultTemplateName:      cfg.whatsappTemplateName,
		DefaultTemplateLanguage:  cfg.whatsappTemplateLanguage,
		DefaultTemplateParamKeys: cfg.whatsappTemplateParamKeys,
		CustomerActionObject:     cfg.customerActionObject,
		TwilioWebhookAuthToken:   cfg.twilioWebhookAuthToken,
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
	httpAddr                  string
	zohoClientID              string
	zohoClientSecret          string
	zohoRefreshToken          string
	zohoOrgID                 string
	attioAPIKey               string
	lowStockThreshold         int
	forceFullSync             bool
	databaseURL               string
	stateDBPath               string
	webAdminToken             string
	attioWebhookToken         string
	whatsappAccessToken       string
	whatsappPhoneNumberID     string
	whatsappAPIVersion        string
	whatsappVerifyToken       string
	whatsappTemplateName      string
	whatsappTemplateLanguage  string
	whatsappTemplateParamKeys []string
	twilioAccountSID          string
	twilioAuthToken           string
	twilioWhatsAppFrom        string
	twilioWebhookAuthToken    string
	customerActionObject      string
}

func loadConfig() config {
	return config{
		httpAddr:                  envHTTPAddr(),
		zohoClientID:              requireEnv("ZOHO_CLIENT_ID"),
		zohoClientSecret:          requireEnv("ZOHO_CLIENT_SECRET"),
		zohoRefreshToken:          requireEnv("ZOHO_REFRESH_TOKEN"),
		zohoOrgID:                 os.Getenv("ZOHO_ORG_ID"),
		attioAPIKey:               requireEnv("ATTIO_API_KEY"),
		lowStockThreshold:         envInt("LOW_STOCK_THRESHOLD", 10),
		forceFullSync:             envBool("FORCE_FULL_SYNC", false),
		databaseURL:               os.Getenv("DATABASE_URL"),
		stateDBPath:               envDefault("STATE_DB_PATH", "./sync_state.db"),
		webAdminToken:             os.Getenv("WEB_ADMIN_TOKEN"),
		attioWebhookToken:         os.Getenv("ATTIO_WEBHOOK_TOKEN"),
		whatsappAccessToken:       envDefault("WHATSAPP_ACCESS_TOKEN", os.Getenv("WHATSAPP_TOKEN")),
		whatsappPhoneNumberID:     os.Getenv("WHATSAPP_PHONE_NUMBER_ID"),
		whatsappAPIVersion:        envDefault("WHATSAPP_GRAPH_VERSION", "v25.0"),
		whatsappVerifyToken:       os.Getenv("WHATSAPP_VERIFY_TOKEN"),
		whatsappTemplateName:      os.Getenv("WHATSAPP_TEMPLATE_NAME"),
		whatsappTemplateLanguage:  envDefault("WHATSAPP_TEMPLATE_LANGUAGE", "en"),
		whatsappTemplateParamKeys: envCSV("WHATSAPP_TEMPLATE_PARAM_KEYS", []string{"name"}),
		twilioAccountSID:          os.Getenv("TWILIO_ACCOUNT_SID"),
		twilioAuthToken:           os.Getenv("TWILIO_AUTH_TOKEN"),
		twilioWhatsAppFrom:        os.Getenv("TWILIO_WHATSAPP_FROM"),
		twilioWebhookAuthToken:    envDefault("TWILIO_WEBHOOK_AUTH_TOKEN", os.Getenv("TWILIO_AUTH_TOKEN")),
		customerActionObject:      envDefault("ATTIO_CUSTOMER_ACTION_OBJECT", "customers"),
	}
}

func requireEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("Required environment variable %s is not set", key)
	}
	return val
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
