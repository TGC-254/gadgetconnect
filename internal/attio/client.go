package attio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"
)

const apiBase = "https://api.attio.com/v2"

// writeRate keeps Attio writes deliberately conservative during bulk syncs.
const writeRate = 100 * time.Millisecond

const maxWriteAttempts = 5

type Client struct {
	httpClient *http.Client
	apiKey     string
	failLog    *log.Logger
	throttle   <-chan time.Time
}

func NewClient(apiKey string) (*Client, error) {
	f, err := os.OpenFile("failed_records.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return nil, fmt.Errorf("opening failed_records.log: %w", err)
	}

	return &Client{
		httpClient: &http.Client{Timeout: 30 * time.Second},
		apiKey:     apiKey,
		failLog:    log.New(f, "", log.LstdFlags),
		throttle:   time.Tick(writeRate),
	}, nil
}

// UpsertRecord upserts a record into an Attio object, matching on the
// specified attribute. Transient Attio failures are retried with backoff.
func (c *Client) UpsertRecord(objectSlug string, matchAttr string, data map[string]interface{}) error {
	if matchAttr == "" {
		return fmt.Errorf("matching attribute is required for %s upsert", objectSlug)
	}

	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"values": data,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshalling upsert payload: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		<-c.throttle // stay around 10 writes/sec during bulk syncs

		reqURL := apiBase + "/objects/" + objectSlug + "/records?" + url.Values{
			"matching_attribute": {matchAttr},
		}.Encode()
		req, err := http.NewRequest("PUT", reqURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("attio request: %w", err)
			sleepBeforeRetry(attempt)
			continue
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if isRetryableStatus(resp.StatusCode) {
			lastErr = fmt.Errorf("attio %d: %s", resp.StatusCode, string(respBody))
			sleepBeforeRetryResponse(resp, attempt)
			continue
		}

		if resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("attio %d: %s", resp.StatusCode, string(respBody))
			c.failLog.Printf("FAILED record=%v error=%v", data[matchAttr], lastErr)
			return lastErr
		}

		return nil
	}

	c.failLog.Printf("FAILED record=%v error=%v (after retries)", data[matchAttr], lastErr)
	return fmt.Errorf("attio upsert failed after retries: %w", lastErr)
}

// FindRecordByAttribute queries Attio for an existing record matching
// a filter. Useful for delta-sync checks before upserting.
func (c *Client) FindRecordByAttribute(objectSlug, attr, value string) (map[string]interface{}, error) {
	payload := map[string]interface{}{
		"filter": map[string]interface{}{
			attr: value,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest("POST", apiBase+"/objects/"+objectSlug+"/records/query", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	<-c.throttle
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("attio query: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("attio query %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, err
	}
	if len(result.Data) == 0 {
		return nil, nil
	}
	return result.Data[0], nil
}

// UpdateRecord updates a record by its Attio record ID.
func (c *Client) UpdateRecord(objectSlug, recordID string, data map[string]interface{}) error {
	if objectSlug == "" || recordID == "" {
		return fmt.Errorf("attio update requires object slug and record id")
	}
	if len(data) == 0 {
		return nil
	}

	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"values": data,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshalling update payload: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		<-c.throttle

		reqURL := apiBase + "/objects/" + url.PathEscape(objectSlug) + "/records/" + url.PathEscape(recordID)
		req, err := http.NewRequest(http.MethodPatch, reqURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("attio update request: %w", err)
			sleepBeforeRetry(attempt)
			continue
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if isRetryableStatus(resp.StatusCode) {
			lastErr = fmt.Errorf("attio update %d: %s", resp.StatusCode, string(respBody))
			sleepBeforeRetryResponse(resp, attempt)
			continue
		}
		if resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("attio update %d: %s", resp.StatusCode, string(respBody))
			c.failLog.Printf("FAILED update object=%s record=%s error=%v", objectSlug, recordID, lastErr)
			return lastErr
		}
		return nil
	}

	c.failLog.Printf("FAILED update object=%s record=%s error=%v (after retries)", objectSlug, recordID, lastErr)
	return fmt.Errorf("attio update failed after retries: %w", lastErr)
}

// AddRecordToList adds a record (by its Attio record ID) to a list.
// This gives pipeline visibility in the Attio UI.
func (c *Client) AddRecordToList(listSlug, parentObject, recordID string, entryData map[string]interface{}) error {
	if listSlug == "" || parentObject == "" || recordID == "" {
		return fmt.Errorf("attio add-to-list requires list slug, parent object, and record id")
	}

	<-c.throttle

	data := map[string]interface{}{
		"parent_record_id": recordID,
		"parent_object":    parentObject,
	}
	if entryData != nil {
		data["entry_values"] = entryData
	} else {
		data["entry_values"] = map[string]interface{}{}
	}
	payload := map[string]interface{}{
		"data": data,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest("PUT", apiBase+"/lists/"+listSlug+"/entries", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("attio add-to-list: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("attio add-to-list %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// UpsertRecordReturningID upserts a record and returns its Attio record ID.
// The runner needs the ID to add the record to lists and create notes.
func (c *Client) UpsertRecordReturningID(objectSlug, matchAttr string, data map[string]interface{}) (string, error) {
	if matchAttr == "" {
		return "", fmt.Errorf("matching attribute is required for %s upsert", objectSlug)
	}

	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"values": data,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshalling upsert payload: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < maxWriteAttempts; attempt++ {
		<-c.throttle

		reqURL := apiBase + "/objects/" + objectSlug + "/records?" + url.Values{
			"matching_attribute": {matchAttr},
		}.Encode()
		req, err := http.NewRequest("PUT", reqURL, bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("attio request: %w", err)
			sleepBeforeRetry(attempt)
			continue
		}

		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if isRetryableStatus(resp.StatusCode) {
			lastErr = fmt.Errorf("attio %d: %s", resp.StatusCode, string(respBody))
			sleepBeforeRetryResponse(resp, attempt)
			continue
		}

		if resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("attio %d: %s", resp.StatusCode, string(respBody))
			c.failLog.Printf("FAILED record=%v error=%v", data[matchAttr], lastErr)
			return "", lastErr
		}

		var result struct {
			Data struct {
				ID struct {
					RecordID string `json:"record_id"`
				} `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(respBody, &result); err != nil {
			return "", fmt.Errorf("parsing upsert response: %w", err)
		}
		if result.Data.ID.RecordID == "" {
			return "", fmt.Errorf("attio upsert response missing record_id for %s %v", objectSlug, data[matchAttr])
		}
		return result.Data.ID.RecordID, nil
	}

	c.failLog.Printf("FAILED record=%v error=%v (after retries)", data[matchAttr], lastErr)
	return "", fmt.Errorf("attio upsert failed after retries: %w", lastErr)
}

// CreateNote attaches a note to a record. Used to give sales reps
// context when a stock signal or status change triggers a workflow.
func (c *Client) CreateNote(objectSlug, recordID, title, content string) error {
	<-c.throttle

	payload := map[string]interface{}{
		"data": map[string]interface{}{
			"parent_object":    objectSlug,
			"parent_record_id": recordID,
			"title":            title,
			"format":           "plaintext",
			"content":          content,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest("POST", apiBase+"/notes", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("attio create note: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("attio note %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

// retryAfterDuration parses the Retry-After header from Attio's 429
// response. Falls back to 1s if the header is missing or unparseable.
func retryAfterDuration(resp *http.Response) time.Duration {
	header := resp.Header.Get("Retry-After")
	if header == "" {
		return time.Second
	}
	if seconds, err := time.ParseDuration(header + "s"); err == nil {
		return seconds
	}
	// Attio sends Retry-After as an HTTP-date per their docs.
	t, err := time.Parse(time.RFC1123, header)
	if err != nil {
		// Try RFC850 and ANSIC as fallbacks per HTTP spec.
		t, err = time.Parse(time.RFC850, header)
		if err != nil {
			t, err = time.Parse(time.ANSIC, header)
			if err != nil {
				return time.Second
			}
		}
	}
	wait := time.Until(t)
	if wait < 0 {
		return time.Second
	}
	return wait
}

func isRetryableStatus(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests || statusCode >= 500
}

func sleepBeforeRetryResponse(resp *http.Response, attempt int) {
	if attempt >= maxWriteAttempts-1 {
		return
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		wait := retryAfterDuration(resp)
		log.Printf("Attio rate limited, waiting %v before retry %d/%d", wait, attempt+1, maxWriteAttempts)
		time.Sleep(wait)
		return
	}
	wait := retryBackoff(attempt)
	log.Printf("Attio returned %d, waiting %v before retry %d/%d", resp.StatusCode, wait, attempt+1, maxWriteAttempts)
	time.Sleep(wait)
}

func sleepBeforeRetry(attempt int) {
	if attempt >= maxWriteAttempts-1 {
		return
	}
	time.Sleep(retryBackoff(attempt))
}

func retryBackoff(attempt int) time.Duration {
	wait := time.Duration(1<<attempt) * time.Second
	if wait > 30*time.Second {
		return 30 * time.Second
	}
	return wait
}
