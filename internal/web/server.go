package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"gadgetconnect/internal/attio"
	"gadgetconnect/internal/state"
	syncsvc "gadgetconnect/internal/sync"
	"gadgetconnect/internal/whatsapp"

	"github.com/gin-gonic/gin"
)

type Config struct {
	AdminToken               string
	AttioWebhookToken        string
	WhatsAppVerifyToken      string
	DefaultTemplateName      string
	DefaultTemplateLanguage  string
	DefaultTemplateParamKeys []string
}

const dashboardCacheTTL = 2 * time.Minute

type Server struct {
	runner   *syncsvc.Runner
	store    state.StateStore
	attio    *attio.Client
	whatsapp *whatsapp.Client
	config   Config

	mu sync.Mutex

	cacheMu        sync.RWMutex
	cachedDash     map[string]interface{}
	cachedDashTime time.Time
}

type marketingContact struct {
	Name              string   `json:"name"`
	Phone             string   `json:"phone"`
	Status            string   `json:"status,omitempty"`
	ZohoCustomerID    string   `json:"zoho_customer_id,omitempty"`
	LastProductBought string   `json:"last_product_bought,omitempty"`
	NextBestOffer     string   `json:"next_best_offer,omitempty"`
	TemplateName      string   `json:"template_name,omitempty"`
	LanguageCode      string   `json:"language_code,omitempty"`
	BodyParameters    []string `json:"body_parameters,omitempty"`
	WhatsAppOptIn     string   `json:"whatsapp_opt_in,omitempty"`
	DoNotContact      string   `json:"do_not_contact,omitempty"`
}

func NewServer(runner *syncsvc.Runner, store state.StateStore, attioClient *attio.Client, whatsappClient *whatsapp.Client, cfg Config) *Server {
	if len(cfg.DefaultTemplateParamKeys) == 0 {
		cfg.DefaultTemplateParamKeys = []string{"name"}
	}
	if strings.TrimSpace(cfg.DefaultTemplateLanguage) == "" {
		cfg.DefaultTemplateLanguage = "en"
	}
	return &Server{
		runner:   runner,
		store:    store,
		attio:    attioClient,
		whatsapp: whatsappClient,
		config:   cfg,
	}
}

func (s *Server) Routes() http.Handler {
	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery())
	router.GET("/", s.handleHome)
	router.GET("/dashboard", s.handleDashboard)
	router.GET("/healthz", s.handleHealth)
	router.GET("/api/status", s.handleStatus)
	router.GET("/api/dashboard", s.handleDashboardAPI)
	router.POST("/sync", s.handleStartSync)
	router.GET("/webhooks/whatsapp", s.handleWhatsAppVerify)
	router.POST("/webhooks/whatsapp", s.handleWhatsAppWebhook)
	router.POST("/attio/whatsapp", s.handleAttioWhatsApp)
	router.POST("/webhooks/attio/whatsapp", s.handleAttioWhatsApp)
	return router
}

func (s *Server) handleHome(c *gin.Context) {
	status := s.currentStatus()
	var body bytes.Buffer
	if err := dashboardTemplate.Execute(&body, map[string]interface{}{
		"Status":                  status,
		"AdminProtected":          s.config.AdminToken != "",
		"WebhookProtected":        s.config.AttioWebhookToken != "",
		"WhatsAppConfigured":      s.whatsapp != nil,
		"DefaultTemplateName":     s.config.DefaultTemplateName,
		"DefaultTemplateLanguage": s.config.DefaultTemplateLanguage,
	}); err != nil {
		log.Printf("render dashboard: %v", err)
		c.String(http.StatusInternalServerError, "failed to render dashboard")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

func (s *Server) handleHealth(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) handleStatus(c *gin.Context) {
	c.JSON(http.StatusOK, s.currentStatus())
}

func (s *Server) dashboardData() map[string]interface{} {
	// Return cached data if fresh enough (avoids hammering Neon on every page load).
	s.cacheMu.RLock()
	if s.cachedDash != nil && time.Since(s.cachedDashTime) < dashboardCacheTTL {
		data := s.cachedDash
		s.cacheMu.RUnlock()
		return data
	}
	s.cacheMu.RUnlock()

	status := s.currentStatus()

	summary, err := s.store.GetLatestSyncSummary()
	if err != nil {
		log.Printf("read sync summary: %v", err)
	}

	runs, err := s.store.GetRecentSyncRuns(10)
	if err != nil {
		log.Printf("read sync runs: %v", err)
	}

	waStats, err := s.store.GetWhatsAppStats()
	if err != nil {
		log.Printf("read whatsapp stats: %v", err)
	}

	recentMsgs, err := s.store.GetRecentWhatsAppMessages(10)
	if err != nil {
		log.Printf("read recent messages: %v", err)
	}

	statusCounts, err := s.store.GetCustomerStatusCounts()
	if err != nil {
		log.Printf("read customer status counts: %v", err)
	}

	totalCustomers := 0
	for _, v := range statusCounts {
		totalCustomers += v
	}

	data := map[string]interface{}{
		"Status":         status,
		"Summary":        summary,
		"Runs":           runs,
		"WAStats":        waStats,
		"RecentMessages": recentMsgs,
		"StatusCounts":   statusCounts,
		"TotalCustomers": totalCustomers,
		"StatusBars":     buildStatusBars(statusCounts, totalCustomers),
	}

	s.cacheMu.Lock()
	s.cachedDash = data
	s.cachedDashTime = time.Now()
	s.cacheMu.Unlock()

	return data
}

// invalidateDashboardCache clears the cached dashboard data (called after sync completes or message is sent).
func (s *Server) invalidateDashboardCache() {
	s.cacheMu.Lock()
	s.cachedDash = nil
	s.cacheMu.Unlock()
}

func (s *Server) handleDashboard(c *gin.Context) {
	data := s.dashboardData()
	var body bytes.Buffer
	if err := clientDashboardTemplate.Execute(&body, data); err != nil {
		log.Printf("render client dashboard: %v", err)
		c.String(http.StatusInternalServerError, "failed to render dashboard")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

func (s *Server) handleDashboardAPI(c *gin.Context) {
	c.JSON(http.StatusOK, s.dashboardData())
}

func (s *Server) handleStartSync(c *gin.Context) {
	if !s.authorizeAdmin(c) {
		return
	}
	runID, err := s.startSync("web")
	if errors.Is(err, state.ErrSyncAlreadyRunning) {
		c.JSON(http.StatusConflict, gin.H{"error": "sync already running"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(c.GetHeader("Accept"), "text/html") {
		c.Redirect(http.StatusSeeOther, "/")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "started", "run_id": runID})
}

func (s *Server) handleWhatsAppVerify(c *gin.Context) {
	mode := c.Query("hub.mode")
	token := c.Query("hub.verify_token")
	challenge := c.Query("hub.challenge")
	if mode == "subscribe" && token != "" && token == s.config.WhatsAppVerifyToken {
		c.String(http.StatusOK, challenge)
		return
	}
	c.String(http.StatusForbidden, "verification failed")
}

func (s *Server) handleWhatsAppWebhook(c *gin.Context) {
	body, _ := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	log.Printf("WhatsApp webhook received: %s", string(body))
	c.JSON(http.StatusOK, gin.H{"status": "received"})
}

func (s *Server) handleAttioWhatsApp(c *gin.Context) {
	if !s.authorizeAttioWebhook(c) {
		return
	}
	if s.whatsapp == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "whatsapp client is not configured"})
		return
	}

	var payload map[string]interface{}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json: " + err.Error()})
		return
	}

	contact := extractMarketingContact(payload, s.config)
	if err := validateMarketingContact(contact); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if blocked, reason := contactBlocked(contact); blocked {
		_ = s.store.RecordWhatsAppMessage(whatsapp.NormalizePhone(contact.Phone), "", "skipped", "")
		c.JSON(http.StatusOK, gin.H{"status": "skipped", "reason": reason})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()

	templateName := firstNonBlank(contact.TemplateName, s.config.DefaultTemplateName, templateForStatus(contact.Status))
	languageCode := firstNonBlank(contact.LanguageCode, s.config.DefaultTemplateLanguage)
	resp, err := s.whatsapp.SendTemplate(ctx, whatsapp.TemplateMessage{
		To:             contact.Phone,
		TemplateName:   templateName,
		LanguageCode:   languageCode,
		BodyParameters: contact.BodyParameters,
	})
	if err != nil {
		log.Printf("whatsapp send failed: %v", err)
		_ = s.store.RecordWhatsAppMessage(whatsapp.NormalizePhone(contact.Phone), templateName, "failed", "")
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}

	messageID := ""
	if len(resp.Messages) > 0 {
		messageID = resp.Messages[0].ID
	}
	_ = s.store.RecordWhatsAppMessage(whatsapp.NormalizePhone(contact.Phone), templateName, "sent", messageID)
	s.invalidateDashboardCache()
	c.JSON(http.StatusOK, gin.H{
		"status":     "sent",
		"message_id": messageID,
		"to":         whatsapp.NormalizePhone(contact.Phone),
		"template":   templateName,
	})
}

func (s *Server) startSync(triggeredBy string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	runID, err := s.store.StartSyncRun(triggeredBy)
	if err != nil {
		return 0, err
	}

	go func() {
		summary, err := s.runner.Run()
		errText := ""
		if err != nil {
			errText = err.Error()
			log.Printf("sync run %d failed: %v", runID, err)
		} else {
			log.Printf("sync run %d finished", runID)
		}
		if finishErr := s.store.FinishSyncRun(runID, errText); finishErr != nil {
			log.Printf("finish sync run %d: %v", runID, finishErr)
		}
		if summary != nil {
			sd := state.SyncSummaryData{
				RunID:              runID,
				CustomersTotal:     summary.CustomersTotal,
				CustomersUpserted:  summary.CustomersUpserted,
				CustomersUnchanged: summary.CustomersUnchanged,
				CustomerErrors:     summary.CustomerErrors,
				ProductsTotal:      summary.ProductsTotal,
				ProductsUpserted:   summary.ProductsUpserted,
				ProductsUnchanged:  summary.ProductsUnchanged,
				ProductErrors:      summary.ProductErrors,
				StockEvents:        summary.StockEvents,
				ContactsFetched:    summary.ContactsFetched,
				OrdersFetched:      summary.OrdersFetched,
			}
			if saveErr := s.store.SaveSyncSummary(runID, sd); saveErr != nil {
				log.Printf("save sync summary %d: %v", runID, saveErr)
			}
		}
		s.invalidateDashboardCache()
	}()
	return runID, nil
}

func (s *Server) currentStatus() state.SyncRunStatus {
	status, err := s.store.GetSyncRunStatus()
	if err != nil {
		log.Printf("read sync status: %v", err)
		return state.SyncRunStatus{LastError: err.Error()}
	}
	return status
}

func (s *Server) authorizeAdmin(c *gin.Context) bool {
	if s.config.AdminToken == "" {
		return true
	}
	if bearerToken(c) == s.config.AdminToken || c.PostForm("admin_token") == s.config.AdminToken || c.GetHeader("X-Admin-Token") == s.config.AdminToken {
		return true
	}
	c.JSON(http.StatusUnauthorized, gin.H{"error": "admin token required"})
	return false
}

func (s *Server) authorizeAttioWebhook(c *gin.Context) bool {
	if s.config.AttioWebhookToken == "" {
		return true
	}
	if bearerToken(c) == s.config.AttioWebhookToken || c.GetHeader("X-Webhook-Token") == s.config.AttioWebhookToken {
		return true
	}
	c.JSON(http.StatusUnauthorized, gin.H{"error": "webhook token required"})
	return false
}

func bearerToken(c *gin.Context) string {
	auth := c.GetHeader("Authorization")
	if !strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[len("Bearer "):])
}

func extractMarketingContact(payload map[string]interface{}, cfg Config) marketingContact {
	contact := marketingContact{
		Name:              lookupString(payload, "name", "customer_name", "full_name"),
		Phone:             lookupString(payload, "whatsapp_number", "whatsapp", "phone", "phone_number", "mobile"),
		Status:            lookupString(payload, "status", "customer_status", "campaign_status"),
		ZohoCustomerID:    lookupString(payload, "zoho_customer_id", "customer_id"),
		LastProductBought: lookupString(payload, "last_product_bought", "last_product", "product_name"),
		NextBestOffer:     lookupString(payload, "next_best_offer", "offer"),
		TemplateName:      lookupString(payload, "template_name", "whatsapp_template_name"),
		LanguageCode:      lookupString(payload, "language_code", "template_language", "whatsapp_language"),
		WhatsAppOptIn:     lookupString(payload, "whatsapp_opt_in", "whatsapp_optin", "opt_in"),
		DoNotContact:      lookupString(payload, "do_not_contact", "dnc"),
	}

	if values := lookupStringSlice(payload, "body_parameters", "template_parameters", "template_params", "parameters"); len(values) > 0 {
		contact.BodyParameters = values
	} else {
		for _, key := range cfg.DefaultTemplateParamKeys {
			if value := lookupString(payload, key); value != "" {
				contact.BodyParameters = append(contact.BodyParameters, value)
			}
		}
	}
	if len(contact.BodyParameters) == 0 && contact.Name != "" {
		contact.BodyParameters = []string{contact.Name}
	}
	return contact
}

func validateMarketingContact(contact marketingContact) error {
	if whatsapp.NormalizePhone(contact.Phone) == "" {
		return errors.New("whatsapp number or phone is required")
	}
	if len(contact.BodyParameters) == 0 && strings.TrimSpace(contact.Name) == "" {
		return errors.New("name is required when body_parameters are not provided")
	}
	return nil
}

func templateForStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "lapsed":
		return "lapsed_reactivation"
	case "risky", "risk", "at risk", "at_risk":
		return "risky_checkin"
	case "active", "warm", "new":
		return "active_upsell"
	default:
		return "lapsed_reactivation"
	}
}

func contactBlocked(contact marketingContact) (bool, string) {
	if isYes(contact.DoNotContact) {
		return true, "do_not_contact is yes"
	}
	if contact.WhatsAppOptIn != "" && !isYes(contact.WhatsAppOptIn) {
		return true, "whatsapp_opt_in is not yes"
	}
	return false, ""
}

func isYes(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	return normalized == "yes" || normalized == "true" || normalized == "1" || normalized == "y"
}

func lookupString(payload interface{}, keys ...string) string {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[normalizeKey(key)] = struct{}{}
	}
	if value, ok := findValue(payload, keySet); ok {
		return valueToString(value)
	}
	return ""
}

func lookupStringSlice(payload interface{}, keys ...string) []string {
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		keySet[normalizeKey(key)] = struct{}{}
	}
	value, ok := findValue(payload, keySet)
	if !ok {
		return nil
	}
	switch v := value.(type) {
	case []interface{}:
		values := make([]string, 0, len(v))
		for _, item := range v {
			if str := valueToString(item); str != "" {
				values = append(values, str)
			}
		}
		return values
	default:
		if str := valueToString(v); str != "" {
			return []string{str}
		}
		return nil
	}
}

func findValue(value interface{}, keys map[string]struct{}) (interface{}, bool) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, item := range v {
			if _, ok := keys[normalizeKey(key)]; ok {
				return item, true
			}
		}
		for _, item := range v {
			if found, ok := findValue(item, keys); ok {
				return found, true
			}
		}
	case []interface{}:
		for _, item := range v {
			if found, ok := findValue(item, keys); ok {
				return found, true
			}
		}
	}
	return nil, false
}

func valueToString(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case float64, bool:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	case map[string]interface{}:
		for _, key := range []string{"value", "text", "phone_number", "original_phone_number", "email_address", "full_name", "name", "title"} {
			if str := valueToString(v[key]); str != "" {
				return str
			}
		}
	case []interface{}:
		for _, item := range v {
			if str := valueToString(item); str != "" {
				return str
			}
		}
	}
	return ""
}

func normalizeKey(key string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func writeJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write json: %v", err)
	}
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
	})
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var dashboardTemplate = template.Must(template.New("dashboard").Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>GadgetConnect Sync</title>
	<style>
		:root { color-scheme: light; font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
		body { margin: 0; background: #f6f7f9; color: #171a1f; }
		header { background: #ffffff; border-bottom: 1px solid #d8dde6; padding: 18px 24px; }
		main { max-width: 1040px; margin: 0 auto; padding: 24px; }
		h1 { font-size: 24px; margin: 0; }
		h2 { font-size: 16px; margin: 0 0 12px; }
		.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 16px; }
		.card { background: #ffffff; border: 1px solid #d8dde6; border-radius: 8px; padding: 16px; }
		.metric { font-size: 28px; font-weight: 700; margin: 6px 0; }
		.muted { color: #5d6675; font-size: 14px; }
		.row { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
		input { min-width: 240px; padding: 10px 12px; border: 1px solid #c5ccd8; border-radius: 6px; font-size: 14px; }
		button { padding: 10px 14px; border: 0; border-radius: 6px; background: #1264a3; color: white; font-weight: 650; cursor: pointer; }
		button:disabled { background: #8fa2b8; cursor: wait; }
		code { background: #eef1f5; border-radius: 4px; padding: 2px 5px; }
		dl { display: grid; grid-template-columns: 170px 1fr; gap: 8px 12px; margin: 0; font-size: 14px; }
		dt { color: #5d6675; }
		dd { margin: 0; }
		.status { display: inline-flex; align-items: center; min-height: 28px; padding: 0 10px; border-radius: 999px; background: #e8f4ec; color: #17663a; font-weight: 650; font-size: 13px; }
		.status.running { background: #fff3cd; color: #8a5a00; }
	</style>
</head>
<body>
	<header>
		<h1>GadgetConnect Sync</h1>
		<div class="muted">Zoho to Attio sync and WhatsApp marketing webhook</div>
	</header>
	<main>
		<div class="grid">
			<section class="card">
				<h2>Sync</h2>
				<div class="status {{if .Status.Running}}running{{end}}">{{if .Status.Running}}Running{{else}}Idle{{end}}</div>
				<div class="metric">{{.Status.RunsSucceeded}} successful</div>
				<div class="muted">{{if .Status.LastDuration}}Last duration: {{.Status.LastDuration}}{{else}}No completed run in this process{{end}}</div>
				<form method="post" action="/sync" style="margin-top:16px">
					<div class="row">
						{{if .AdminProtected}}<input name="admin_token" type="password" placeholder="Admin token" autocomplete="current-password">{{end}}
						<button type="submit" {{if .Status.Running}}disabled{{end}}>Run Sync</button>
					</div>
				</form>
			</section>
			<section class="card">
				<h2>WhatsApp</h2>
				<dl>
					<dt>Cloud API</dt><dd>{{if .WhatsAppConfigured}}Configured{{else}}Missing env vars{{end}}</dd>
					<dt>Template</dt><dd><code>{{.DefaultTemplateName}}</code></dd>
					<dt>Language</dt><dd><code>{{.DefaultTemplateLanguage}}</code></dd>
					<dt>Attio webhook</dt><dd><code>POST /attio/whatsapp</code></dd>
					<dt>Webhook auth</dt><dd>{{if .WebhookProtected}}Bearer token{{else}}Not configured{{end}}</dd>
				</dl>
			</section>
		</div>
		<section class="card" style="margin-top:16px">
			<h2>Last Run</h2>
			<dl>
				<dt>Started</dt><dd>{{if .Status.LastStartedAt.IsZero}}-{{else}}{{.Status.LastStartedAt}}{{end}}</dd>
				<dt>Finished</dt><dd>{{if .Status.LastFinishedAt.IsZero}}-{{else}}{{.Status.LastFinishedAt}}{{end}}</dd>
				<dt>Triggered by</dt><dd>{{if .Status.LastTriggeredBy}}{{.Status.LastTriggeredBy}}{{else}}-{{end}}</dd>
				<dt>Error</dt><dd>{{if .Status.LastError}}{{.Status.LastError}}{{else}}-{{end}}</dd>
			</dl>
		</section>
	</main>
</body>
</html>`))
