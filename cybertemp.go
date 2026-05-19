// Package cybertemp is the Go SDK for CyberTemp — disposable email
// inboxes for testing, automation, and OTP flows.
//
// Quickstart:
//
//	c := cybertemp.New("tk_...")
//	inbox, err := c.CreateInbox(ctx, nil)
//	otp, err := c.WaitForOTP(ctx, inbox.ID, 30*time.Second)
//
// Error model:
//   - *UpgradeRequiredError when a tier/cap blocks the call (402/403, or
//     429 with a daily-cap trigger). Read RequiredTier / UpgradeURL.
//   - *RateLimitError on per-second 429 with RetryAfter populated.
//   - *APIError for everything else; carries the raw payload.
package cybertemp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the public CyberTemp API. Override with
	// Client.BaseURL for self-hosted or staging environments.
	DefaultBaseURL = "https://api.cybertemp.xyz"
	userAgent      = "cybertemp-go/0.1.0"
)

// ---- types ----

// Inbox is a disposable email inbox returned by CreateInbox / ListInboxes.
type Inbox struct {
	ID        string `json:"id"`
	Address   string `json:"address"`
	CreatedAt string `json:"created_at,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// Message is one email inside an inbox.
type Message struct {
	ID         string `json:"id"`
	From       string `json:"from"`
	Subject    string `json:"subject"`
	BodyText   string `json:"body_text,omitempty"`
	BodyHTML   string `json:"body_html,omitempty"`
	ReceivedAt string `json:"received_at,omitempty"`
}

// CreateInboxOptions are the optional fields on CreateInbox.
type CreateInboxOptions struct {
	Username string `json:"username,omitempty"`
	Domain   string `json:"domain,omitempty"`
}

// WaitOptions controls polling behaviour for WaitForMessage / WaitForOTP.
type WaitOptions struct {
	PollInterval   time.Duration
	SinceMessageID string
}

// ---- errors ----

// Error is the base SDK error. UpgradeRequiredError and RateLimitError
// both embed it. The Payload map is the structured JSON body the API
// returned — useful for surfacing user-facing CTAs.
type APIError struct {
	Message string
	Status  int
	Payload map[string]any
}

func (e *APIError) Error() string { return e.Message }

// UpgradeRequiredError is returned when the user's plan doesn't include
// a requested feature, or when they hit an inbox/daily/soft cap. Read
// RequiredTier and UpgradeURL to render an in-product upsell.
type UpgradeRequiredError struct {
	*APIError
	Trigger      string
	RequiredTier string
	UpgradeURL   string
	ContactURL   string
	CTALabel     string
	CurrentUsage *Usage
}

// Usage is the {used, limit} pair attached to cap-related errors.
type Usage struct {
	Used  int64 `json:"used"`
	Limit int64 `json:"limit"`
}

// RateLimitError is the per-second rate-limit 429. RetryAfter comes from
// the Retry-After header.
type RateLimitError struct {
	*APIError
	RetryAfter time.Duration
}

// ---- client ----

// Client is the CyberTemp HTTP client. Safe for concurrent use.
type Client struct {
	apiKey  string
	BaseURL string
	HTTP    *http.Client
}

// New returns a Client with sensible defaults. apiKey is required.
func New(apiKey string) *Client {
	return &Client{
		apiKey:  apiKey,
		BaseURL: DefaultBaseURL,
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) do(
	ctx context.Context,
	method, path string,
	query url.Values,
	body any,
) (json.RawMessage, error) {
	if c.apiKey == "" {
		return nil, errors.New(
			"cybertemp: api key is required. Get one at https://cybertemp.xyz/settings",
		)
	}

	u := strings.TrimRight(c.BaseURL, "/") + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-KEY", c.apiKey)
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}

	// Error path. Parse payload, classify, return.
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	msg, _ := payload["message"].(string)
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	base := &APIError{Message: msg, Status: resp.StatusCode, Payload: payload}

	switch resp.StatusCode {
	case 402, 403:
		return nil, upgradeFromPayload(base, payload)
	case 429:
		trigger, _ := payload["trigger"].(string)
		// daily_cap / soft cap come back as 429 but are upsells, not
		// "retry in 30s" rate limits.
		if trigger == "rate_limit_daily" || trigger == "elite_soft_cap" {
			return nil, upgradeFromPayload(base, payload)
		}
		retryAfterStr := resp.Header.Get("Retry-After")
		retryAfter, _ := strconv.Atoi(retryAfterStr)
		if retryAfter <= 0 {
			retryAfter = 1
		}
		return nil, &RateLimitError{
			APIError:   base,
			RetryAfter: time.Duration(retryAfter) * time.Second,
		}
	}
	return nil, base
}

func upgradeFromPayload(base *APIError, payload map[string]any) *UpgradeRequiredError {
	e := &UpgradeRequiredError{APIError: base}
	if v, ok := payload["trigger"].(string); ok {
		e.Trigger = v
	}
	if v, ok := payload["required_tier"].(string); ok {
		e.RequiredTier = v
	}
	if v, ok := payload["upgrade_url"].(string); ok {
		e.UpgradeURL = v
	}
	if v, ok := payload["contact_url"].(string); ok {
		e.ContactURL = v
	}
	if v, ok := payload["cta_label"].(string); ok {
		e.CTALabel = v
	}
	if u, ok := payload["current_usage"].(map[string]any); ok {
		used, _ := u["used"].(float64)
		limit, _ := u["limit"].(float64)
		e.CurrentUsage = &Usage{Used: int64(used), Limit: int64(limit)}
	}
	return e
}

// ---- inbox ops ----

// CreateInbox allocates a new disposable inbox. opts may be nil.
//
// The CyberTemp API materialises inboxes lazily — the first /getMail
// call against an unused address creates it. CreateInbox here picks a
// domain (the caller's `Domain` or the first public domain), generates
// a random local part if needed, and warms the inbox with a single
// read so the server has it on record.
func (c *Client) CreateInbox(ctx context.Context, opts *CreateInboxOptions) (*Inbox, error) {
	domain := ""
	username := ""
	if opts != nil {
		domain = opts.Domain
		username = opts.Username
	}
	if domain == "" {
		raw, err := c.do(ctx, http.MethodGet, "/getDomains", nil, nil)
		if err != nil {
			return nil, err
		}
		var dwrap struct {
			Domains []string `json:"domains"`
		}
		if err := json.Unmarshal(raw, &dwrap); err == nil && len(dwrap.Domains) > 0 {
			domain = dwrap.Domains[0]
		} else {
			domain = "cybertemp.xyz"
		}
	}
	if username == "" {
		username = randomLocalPart()
	}
	address := username + "@" + domain
	// Warm the inbox.
	if _, err := c.ReadMessages(ctx, address, 1, 0); err != nil {
		return nil, err
	}
	return &Inbox{ID: address, Address: address}, nil
}

// ListInboxes — the standalone API doesn't expose a per-user inbox list.
// Inboxes are addressed by their email; callers should track addresses
// they've created. This method returns nil so loop-shaped code still
// compiles.
func (c *Client) ListInboxes(_ context.Context) ([]Inbox, error) {
	return nil, nil
}

// ReadMessages fetches the messages in an inbox. Most-recent first.
func (c *Client) ReadMessages(
	ctx context.Context,
	inboxIDOrAddress string,
	limit, offset int,
) ([]Message, error) {
	q := url.Values{}
	q.Set("email", inboxIDOrAddress)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	raw, err := c.do(ctx, http.MethodGet, "/getMail", q, nil)
	if err != nil {
		return nil, err
	}
	// The endpoint returns the array under "emails" (legacy naming) or
	// a top-level array. Try both shapes.
	var wrap struct {
		Messages []Message `json:"messages"`
		Emails   []Message `json:"emails"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		var arr []Message
		if err2 := json.Unmarshal(raw, &arr); err2 == nil {
			return arr, nil
		}
		return nil, err
	}
	if len(wrap.Messages) > 0 {
		return wrap.Messages, nil
	}
	return wrap.Emails, nil
}

// WaitForMessage polls until a new message arrives in the inbox, or
// timeout elapses. opts may be nil.
func (c *Client) WaitForMessage(
	ctx context.Context,
	inboxIDOrAddress string,
	timeout time.Duration,
	opts *WaitOptions,
) (*Message, error) {
	pollInterval := 2 * time.Second
	var sinceID string
	if opts != nil {
		if opts.PollInterval > 0 {
			pollInterval = opts.PollInterval
			if pollInterval < 500*time.Millisecond {
				pollInterval = 500 * time.Millisecond
			}
		}
		sinceID = opts.SinceMessageID
	}

	deadline := time.Now().Add(timeout)
	seen := map[string]struct{}{}
	if sinceID != "" {
		seen[sinceID] = struct{}{}
	}
	for time.Now().Before(deadline) {
		msgs, err := c.ReadMessages(ctx, inboxIDOrAddress, 5, 0)
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			if _, dup := seen[m.ID]; !dup {
				return &m, nil
			}
		}
		for _, m := range msgs {
			seen[m.ID] = struct{}{}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
	return nil, &APIError{
		Message: fmt.Sprintf("timed out after %s waiting for a message", timeout),
		Status:  408,
		Payload: map[string]any{"error": "timeout"},
	}
}

// WaitForOTP delegates to the server-side /extract-otp endpoint (Pro+).
// Free / Eco accounts get an *UpgradeRequiredError pointing at the
// upgrade URL.
func (c *Client) WaitForOTP(
	ctx context.Context,
	inboxIDOrAddress string,
	timeout time.Duration,
) (string, error) {
	body := map[string]any{
		"inbox":           inboxIDOrAddress,
		"timeout_seconds": int(timeout.Seconds()),
	}
	raw, err := c.do(ctx, http.MethodPost, "/extract-otp", nil, body)
	if err != nil {
		return "", err
	}
	var out struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	return out.Code, nil
}

// DeleteInbox removes the inbox and frees up a slot against your plan.
func (c *Client) DeleteInbox(ctx context.Context, inboxIDOrAddress string) error {
	// /inbox/:email is the canonical path on the standalone API.
	path := "/inbox/" + url.PathEscape(inboxIDOrAddress)
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil)
	return err
}

// randomLocalPart returns 10 url-safe characters suitable as the local
// part of an email address. Enough entropy that callers don't collide
// on a shared domain.
func randomLocalPart() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 10)
	for i := range b {
		b[i] = alphabet[time.Now().UnixNano()%int64(len(alphabet))]
		time.Sleep(time.Nanosecond)
	}
	return string(b)
}
