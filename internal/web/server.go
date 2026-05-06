package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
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
	"gadgetconnect/internal/twilio"
	"gadgetconnect/internal/whatsapp"
	"gadgetconnect/internal/zoho"

	"github.com/gin-gonic/gin"
)

type Config struct {
	AdminToken               string
	AttioWebhookToken        string
	WhatsAppVerifyToken      string
	DefaultTemplateName      string
	DefaultTemplateLanguage  string
	DefaultTemplateParamKeys []string
	CustomerActionObject     string
	TwilioWebhookAuthToken   string
}

const dashboardCacheTTL = 2 * time.Minute
const adminCookieName = "gadgetconnect_admin"

type Server struct {
	runner   *syncsvc.Runner
	store    state.StateStore
	attio    *attio.Client
	whatsapp *whatsapp.Client
	twilio   *twilio.Client
	zoho     *zoho.Client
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

func NewServer(runner *syncsvc.Runner, store state.StateStore, attioClient *attio.Client, whatsappClient *whatsapp.Client, twilioClient *twilio.Client, zohoClient *zoho.Client, cfg Config) *Server {
	if len(cfg.DefaultTemplateParamKeys) == 0 {
		cfg.DefaultTemplateParamKeys = []string{"name"}
	}
	if strings.TrimSpace(cfg.DefaultTemplateLanguage) == "" {
		cfg.DefaultTemplateLanguage = "en"
	}
	if strings.TrimSpace(cfg.CustomerActionObject) == "" {
		cfg.CustomerActionObject = "customers"
	}
	return &Server{
		runner:   runner,
		store:    store,
		attio:    attioClient,
		whatsapp: whatsappClient,
		twilio:   twilioClient,
		zoho:     zohoClient,
		config:   cfg,
	}
}

func (s *Server) Routes() http.Handler {
	router := gin.New()
	router.Use(gin.Logger(), gin.Recovery())
	router.GET("/", s.handleDashboard)
	router.GET("/dashboard", s.handleDashboard)
	router.GET("/admin", s.handleAdmin)
	router.POST("/admin/login", s.handleAdminLogin)
	router.POST("/admin/logout", s.handleAdminLogout)
	router.GET("/healthz", s.handleHealth)
	router.GET("/api/status", s.handleStatus)
	router.GET("/api/dashboard", s.handleDashboardAPI)
	router.POST("/sync", s.handleStartSync)
	router.GET("/webhooks/whatsapp", s.handleWhatsAppVerify)
	router.POST("/webhooks/whatsapp", s.handleWhatsAppWebhook)
	router.POST("/attio/whatsapp", s.handleAttioWhatsApp)
	router.POST("/webhooks/attio/whatsapp", s.handleAttioWhatsApp)
	router.POST("/customer-action-check", s.handleCustomerActionCheck)
	router.POST("/webhooks/twilio/whatsapp", s.handleTwilioWhatsAppWebhook)
	return router
}

func (s *Server) handleAdmin(c *gin.Context) {
	if !s.hasAdminAccess(c) {
		s.renderAdminLogin(c, "")
		return
	}

	status := s.currentStatus()
	var body bytes.Buffer
	if err := adminTemplate.Execute(&body, map[string]interface{}{
		"Status":         status,
		"AdminProtected": s.config.AdminToken != "",
	}); err != nil {
		log.Printf("render admin: %v", err)
		c.String(http.StatusInternalServerError, "failed to render admin")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", body.Bytes())
}

func (s *Server) handleAdminLogin(c *gin.Context) {
	if s.config.AdminToken == "" {
		c.Redirect(http.StatusSeeOther, "/admin")
		return
	}
	if !s.adminTokenMatches(c.PostForm("admin_token")) {
		s.renderAdminLogin(c, "Invalid admin password")
		return
	}
	s.setAdminCookie(c, s.adminCookieValue(), int((12 * time.Hour).Seconds()))
	c.Redirect(http.StatusSeeOther, "/admin")
}

func (s *Server) handleAdminLogout(c *gin.Context) {
	s.setAdminCookie(c, "", -1)
	c.Redirect(http.StatusSeeOther, "/admin")
}

func (s *Server) renderAdminLogin(c *gin.Context, errText string) {
	var body bytes.Buffer
	if err := adminLoginTemplate.Execute(&body, map[string]interface{}{"Error": errText}); err != nil {
		log.Printf("render admin login: %v", err)
		c.String(http.StatusInternalServerError, "failed to render admin login")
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
	redirectTo := safeRedirectPath(c.PostForm("redirect"))
	if redirectTo != "" || strings.Contains(c.GetHeader("Accept"), "text/html") {
		if redirectTo == "" {
			redirectTo = "/admin"
		}
		c.Redirect(http.StatusSeeOther, redirectTo)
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
	if s.hasAdminAccess(c) {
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

func (s *Server) hasAdminAccess(c *gin.Context) bool {
	if s.config.AdminToken == "" {
		return true
	}
	if s.adminTokenMatches(bearerToken(c)) || s.adminTokenMatches(c.PostForm("admin_token")) || s.adminTokenMatches(c.GetHeader("X-Admin-Token")) {
		return true
	}
	cookie, err := c.Cookie(adminCookieName)
	if err != nil {
		return false
	}
	expected := s.adminCookieValue()
	return subtle.ConstantTimeCompare([]byte(cookie), []byte(expected)) == 1
}

func (s *Server) adminTokenMatches(candidate string) bool {
	if s.config.AdminToken == "" {
		return true
	}
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.config.AdminToken)) == 1
}

func (s *Server) adminCookieValue() string {
	sum := sha256.Sum256([]byte(s.config.AdminToken))
	return hex.EncodeToString(sum[:])
}

func (s *Server) setAdminCookie(c *gin.Context, value string, maxAge int) {
	c.SetSameSite(http.SameSiteLaxMode)
	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	c.SetCookie(adminCookieName, value, maxAge, "/", "", secure, true)
}

func safeRedirectPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	return path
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

var adminTemplate = template.Must(template.New("admin").Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>GadgetConnect Admin</title>
	<style>
		:root { color-scheme: light; font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
		* { box-sizing: border-box; }
		body { margin: 0; background: #f6f7f9; color: #171a1f; }
		header { background: #ffffff; border-bottom: 1px solid #d8dde6; padding: 18px 24px; display: flex; align-items: center; justify-content: space-between; }
		header h1 { font-size: 20px; margin: 0; }
		main { max-width: 520px; margin: 48px auto; padding: 0 24px; }
		.card { background: #ffffff; border: 1px solid #d8dde6; border-radius: 10px; padding: 24px; }
		.card h2 { font-size: 15px; color: #5d6675; text-transform: uppercase; letter-spacing: 0.5px; margin: 0 0 16px; font-weight: 600; }
		.metric { font-size: 32px; font-weight: 700; margin: 4px 0; }
		.muted { color: #5d6675; font-size: 13px; }
		.pill { display: inline-flex; align-items: center; padding: 3px 10px; border-radius: 999px; font-weight: 600; font-size: 12px; }
		.status-running { background: #fff3cd; color: #8a5a00; }
		.status-idle { background: #e8f4ec; color: #17663a; }
		.field { margin-top: 16px; }
		.field label { display: block; font-size: 13px; font-weight: 600; color: #5d6675; margin-bottom: 6px; }
		.field input { width: 100%; padding: 10px 12px; border: 1px solid #c5ccd8; border-radius: 6px; font-size: 14px; }
		.btn { display: block; width: 100%; margin-top: 16px; padding: 12px; border: 0; border-radius: 8px; background: #1264a3; color: white; font-weight: 650; font-size: 15px; cursor: pointer; }
		.btn:disabled { background: #8fa2b8; cursor: wait; }
		.last-run { margin-top: 20px; padding-top: 16px; border-top: 1px solid #eef1f5; }
		.last-run dl { display: grid; grid-template-columns: 110px 1fr; gap: 6px 12px; margin: 0; font-size: 13px; }
		.last-run dt { color: #5d6675; }
		.last-run dd { margin: 0; }
		.error-text { color: #b91c1c; }
		.nav-link { font-size: 13px; color: #1264a3; text-decoration: none; font-weight: 600; }
		.nav-link:hover { text-decoration: underline; }
		.link-button { border: 0; background: transparent; color: #1264a3; font-size: 13px; font-weight: 600; cursor: pointer; padding: 0; }
		.link-button:hover { text-decoration: underline; }
	</style>
</head>
<body>
	<header>
		<h1>GadgetConnect Admin</h1>
		<div style="display:flex;gap:14px;align-items:center">
			<a href="/" class="nav-link">View Dashboard</a>
			{{if .AdminProtected}}<form method="post" action="/admin/logout" style="margin:0"><button class="link-button" type="submit">Log out</button></form>{{end}}
		</div>
	</header>
	<main>
		<div class="card">
			<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px">
				<h2 style="margin:0">Sync Control</h2>
				<span class="pill {{if .Status.Running}}status-running{{else}}status-idle{{end}}">
					{{if .Status.Running}}Syncing...{{else}}Idle{{end}}
				</span>
			</div>

			<div class="metric">{{.Status.RunsSucceeded}} <span style="font-size:14px;font-weight:400;color:#5d6675">successful runs</span></div>
			<div class="muted">{{.Status.RunsFailed}} failed</div>

			<form method="post" action="/sync">
				<input type="hidden" name="redirect" value="/admin">
				<button type="submit" class="btn" {{if .Status.Running}}disabled{{end}}>
					{{if .Status.Running}}Sync In Progress...{{else}}Run Sync Now{{end}}
				</button>
			</form>

			{{if not .Status.LastStartedAt.IsZero}}
			<div class="last-run">
				<h2>Last Run</h2>
				<dl>
					<dt>Started</dt><dd>{{.Status.LastStartedAt}}</dd>
					<dt>Finished</dt><dd>{{if .Status.LastFinishedAt.IsZero}}-{{else}}{{.Status.LastFinishedAt}}{{end}}</dd>
					<dt>Duration</dt><dd>{{if .Status.LastDuration}}{{.Status.LastDuration}}{{else}}-{{end}}</dd>
					<dt>Triggered by</dt><dd>{{if .Status.LastTriggeredBy}}{{.Status.LastTriggeredBy}}{{else}}-{{end}}</dd>
					{{if .Status.LastError}}<dt>Error</dt><dd class="error-text">{{.Status.LastError}}</dd>{{end}}
				</dl>
			</div>
			{{end}}
		</div>
	</main>
</body>
</html>`))

var adminLoginTemplate = template.Must(template.New("admin-login").Parse(`<!doctype html>
<html lang="en">
<head>
	<meta charset="utf-8">
	<meta name="viewport" content="width=device-width, initial-scale=1">
	<title>GadgetConnect Admin</title>
	<style>
		:root { color-scheme: light; font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; }
		* { box-sizing: border-box; }
		body { margin: 0; min-height: 100vh; display: grid; place-items: center; background: #f6f7f9; color: #171a1f; padding: 24px; }
		.card { width: 100%; max-width: 420px; background: #ffffff; border: 1px solid #d8dde6; border-radius: 10px; padding: 24px; }
		h1 { font-size: 20px; margin: 0 0 6px; }
		p { margin: 0 0 18px; color: #5d6675; font-size: 14px; }
		label { display: block; font-size: 13px; font-weight: 600; color: #5d6675; margin-bottom: 6px; }
		input { width: 100%; padding: 11px 12px; border: 1px solid #c5ccd8; border-radius: 6px; font-size: 14px; }
		button { display: block; width: 100%; margin-top: 16px; padding: 12px; border: 0; border-radius: 8px; background: #1264a3; color: white; font-weight: 650; font-size: 15px; cursor: pointer; }
		.error { background: #fee2e2; color: #991b1b; border-radius: 6px; padding: 10px 12px; margin-bottom: 14px; font-size: 13px; }
		.nav-link { display: inline-block; margin-top: 14px; color: #1264a3; text-decoration: none; font-size: 13px; font-weight: 600; }
	</style>
</head>
<body>
	<main class="card">
		<h1>GadgetConnect Admin</h1>
		<p>Admin access is required to run sync jobs.</p>
		{{if .Error}}<div class="error">{{.Error}}</div>{{end}}
		<form method="post" action="/admin/login">
			<label for="admin_token">Admin password</label>
			<input id="admin_token" name="admin_token" type="password" autocomplete="current-password" autofocus>
			<button type="submit">Continue</button>
		</form>
		<a href="/" class="nav-link">Back to dashboard</a>
	</main>
</body>
</html>`))
