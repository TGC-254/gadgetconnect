package zoho

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gadgetconnect/internal/state"
)

const (
	authURL = "https://accounts.zoho.com/oauth/v2/token"
	apiBase = "https://www.zohoapis.com/books/v3"

	// Zoho Books allows 100 requests/min. We pace at ~80/min for headroom.
	requestInterval = 750 * time.Millisecond
)

var ErrDailyRateLimit = errors.New("zoho daily API limit exceeded")

type Client struct {
	httpClient   *http.Client
	clientID     string
	clientSecret string
	refreshToken string
	accessToken  string
	orgID        string
	store        state.StateStore
	mu           sync.Mutex
	throttle     <-chan time.Time
}

func NewClient(clientID, clientSecret, refreshToken, orgID string, store state.StateStore) (*Client, error) {
	c := &Client{
		httpClient:   &http.Client{Timeout: 30 * time.Second},
		clientID:     clientID,
		clientSecret: clientSecret,
		refreshToken: refreshToken,
		orgID:        orgID,
		store:        store,
		throttle:     time.Tick(requestInterval),
	}

	// Try to load a persisted access token first.
	access, refresh, err := store.GetOAuthTokens()
	if err != nil {
		return nil, fmt.Errorf("loading tokens: %w", err)
	}
	if access != "" {
		c.accessToken = access
	}
	if refresh != "" {
		c.refreshToken = refresh
	}

	// If we have no access token, do an initial refresh.
	if c.accessToken == "" {
		if err := c.RefreshAccessToken(); err != nil {
			return nil, fmt.Errorf("initial token refresh: %w", err)
		}
	}

	return c, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error,omitempty"`
}

type APIError struct {
	Path       string
	StatusCode int
	Code       int
	Message    string
	Body       string
}

func (e *APIError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("zoho %s returned %d: %s", e.Path, e.StatusCode, e.Body)
	}
	return fmt.Sprintf("zoho %s returned %d", e.Path, e.StatusCode)
}

func (e *APIError) Is(target error) bool {
	return target == ErrDailyRateLimit && e.StatusCode == http.StatusTooManyRequests && e.Code == 45
}

func newAPIError(path string, statusCode int, body []byte) *APIError {
	apiErr := &APIError{
		Path:       path,
		StatusCode: statusCode,
		Body:       strings.TrimSpace(string(body)),
	}
	var payload struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		apiErr.Code = payload.Code
		apiErr.Message = payload.Message
	}
	return apiErr
}

func (c *Client) RefreshAccessToken() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	data := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.clientID},
		"client_secret": {c.clientSecret},
		"refresh_token": {c.refreshToken},
	}

	resp, err := c.httpClient.Post(authURL, "application/x-www-form-urlencoded", strings.NewReader(data.Encode()))
	if err != nil {
		return fmt.Errorf("token request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading token response: %w", err)
	}

	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		return fmt.Errorf("parsing token response: %w", err)
	}
	if tok.Error != "" {
		return fmt.Errorf("zoho auth error: %s", tok.Error)
	}

	c.accessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		c.refreshToken = tok.RefreshToken
	}

	if err := c.store.SetOAuthTokens(c.accessToken, c.refreshToken); err != nil {
		log.Printf("WARNING: failed to persist tokens: %v", err)
	}

	return nil
}

// Get makes an authenticated GET to the Zoho Books API. It automatically
// injects organization_id, respects rate limits, and retries on 401.
func (c *Client) Get(path string, params url.Values) ([]byte, error) {
	return c.doGet(path, params, true)
}

func (c *Client) doGet(path string, params url.Values, retryOnAuth bool) ([]byte, error) {
	<-c.throttle // stay under 100 req/min

	if params == nil {
		params = url.Values{}
	}
	params.Set("organization_id", c.orgID)

	u := apiBase + path + "?" + params.Encode()

	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	req.Header.Set("Authorization", "Zoho-oauthtoken "+c.accessToken)
	c.mu.Unlock()

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("zoho request %s: %w", path, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	// Token expired — refresh and retry once.
	if resp.StatusCode == http.StatusUnauthorized && retryOnAuth {
		if err := c.RefreshAccessToken(); err != nil {
			return nil, fmt.Errorf("token refresh after 401: %w", err)
		}
		return c.doGet(path, params, false)
	}

	// Zoho Books rate limit (429) — wait and retry once.
	if resp.StatusCode == http.StatusTooManyRequests {
		apiErr := newAPIError(path, resp.StatusCode, body)
		if errors.Is(apiErr, ErrDailyRateLimit) {
			return nil, apiErr
		}
		if retryOnAuth {
			wait := retryAfter(resp.Header.Get("Retry-After"), 60*time.Second)
			log.Printf("Zoho Books rate limited, waiting %s...", wait)
			time.Sleep(wait)
			return c.doGet(path, params, false)
		}
		return nil, apiErr
	}

	if resp.StatusCode >= 400 {
		return nil, newAPIError(path, resp.StatusCode, body)
	}

	return body, nil
}

func retryAfter(value string, fallback time.Duration) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if retryAt, err := http.ParseTime(value); err == nil {
		if wait := time.Until(retryAt); wait > 0 {
			return wait
		}
	}
	return fallback
}
