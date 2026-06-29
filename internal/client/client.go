// Package client provides an authenticated HTTP client for the commercetools Checkout API.
package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/commercetools/checkout-data-sync/internal/config"
)

// Client is an authenticated Checkout API client for a single project.
// Client methods are safe for concurrent use: token refresh is guarded by a
// mutex and the underlying http.Client shares a tuned transport across calls.
type Client struct {
	http        *http.Client
	cfg         config.ProjectConfig
	tokenMu     sync.Mutex
	accessToken string
	tokenExpiry time.Time
	metrics     *Metrics
}

// Metrics returns the per-client metrics collector. Never nil.
func (c *Client) Metrics() *Metrics { return c.metrics }

// newTransport builds an http.Transport tuned for concurrent use against a
// single API host. Defaults (MaxIdleConnsPerHost=2) would serialise most of
// the migration traffic; these values raise the ceiling so a worker pool of
// ~16 goroutines can actually reuse keep-alive connections.
func newTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   64,
		MaxConnsPerHost:       64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// ctError is the standard commercetools error envelope.
type ctError struct {
	Message string `json:"message"`
	Errors  []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// HTTPError represents an unsuccessful HTTP response from the Checkout API.
// Callers can use errors.As to inspect the status code rather than parsing
// the error string.
type HTTPError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

// New creates a Client and eagerly fetches an OAuth2 client-credentials token.
func New(cfg config.ProjectConfig) (*Client, error) {
	c := &Client{
		http: &http.Client{
			Timeout:   60 * time.Second,
			Transport: newTransport(),
		},
		cfg:     cfg,
		metrics: newMetrics(),
	}
	if err := c.fetchToken(context.Background()); err != nil {
		return nil, fmt.Errorf("authenticating against %s: %w", cfg.AuthURL, err)
	}
	return c, nil
}

// fetchToken makes the OAuth2 token request. Callers must hold c.tokenMu.
func (c *Client) fetchToken(ctx context.Context) error {
	form := url.Values{"grant_type": {"client_credentials"}}
	if c.cfg.Scopes != "" {
		form.Set("scope", c.cfg.Scopes)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.AuthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	creds := base64.StdEncoding.EncodeToString([]byte(c.cfg.ClientID + ":" + c.cfg.ClientSecret))
	req.Header.Set("Authorization", "Basic "+creds)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		c.metrics.record(0, time.Since(start), true, 0)
		return fmt.Errorf("token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	c.metrics.record(resp.StatusCode, time.Since(start), false, len(body))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("token endpoint returned HTTP %d: %s", resp.StatusCode, body)
	}

	var t tokenResponse
	if err := json.Unmarshal(body, &t); err != nil {
		return fmt.Errorf("parsing token response: %w", err)
	}
	c.accessToken = t.AccessToken
	// Refresh 30 seconds before the token expires to avoid races.
	c.tokenExpiry = time.Now().Add(time.Duration(t.ExpiresIn-30) * time.Second)
	return nil
}

// ensureToken refreshes the OAuth2 token if it has expired. Safe for
// concurrent use — only one goroutine will refresh at a time, and any
// goroutines waiting on the mutex recheck the expiry before re-requesting.
func (c *Client) ensureToken(ctx context.Context) (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if time.Now().Before(c.tokenExpiry) {
		return c.accessToken, nil
	}
	if err := c.fetchToken(ctx); err != nil {
		return "", err
	}
	return c.accessToken, nil
}

// baseURL returns the project-scoped API root, e.g. https://checkout.example.com/my-project.
func (c *Client) baseURL() string {
	return strings.TrimRight(c.cfg.CheckoutAPIURL, "/") + "/" + c.cfg.ProjectKey
}

// Get performs a GET against the client's base URL and decodes the JSON response into result.
func (c *Client) Get(ctx context.Context, path string, result interface{}) error {
	return c.do(ctx, http.MethodGet, path, nil, result, http.StatusOK)
}

// GetURL performs a GET against a fully-qualified URL (bypassing the client's
// base URL) and decodes the JSON response into result. Used for APIs on
// different hosts that share the same auth token, e.g. the Connect API.
func (c *Client) GetURL(ctx context.Context, fullURL string, result interface{}) error {
	return c.doURL(ctx, http.MethodGet, fullURL, nil, result, http.StatusOK)
}

// Post performs a POST with a JSON body and decodes the response into result (may be nil).
func (c *Client) Post(ctx context.Context, path string, reqBody interface{}, result interface{}) error {
	return c.do(ctx, http.MethodPost, path, reqBody, result, http.StatusOK, http.StatusCreated)
}

func (c *Client) do(ctx context.Context, method, path string, body interface{}, result interface{}, acceptStatus ...int) error {
	return c.doURL(ctx, method, c.baseURL()+path, body, result, acceptStatus...)
}

func (c *Client) doURL(ctx context.Context, method, fullURL string, body interface{}, result interface{}, acceptStatus ...int) error {
	token, err := c.ensureToken(ctx)
	if err != nil {
		return err
	}

	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshaling request body: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, fullURL, reqBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		c.metrics.record(0, time.Since(start), true, 0)
		return fmt.Errorf("%s %s: %w", method, fullURL, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	c.metrics.record(resp.StatusCode, time.Since(start), false, len(respBody))

	for _, s := range acceptStatus {
		if resp.StatusCode == s {
			if result != nil {
				return json.Unmarshal(respBody, result)
			}
			return nil
		}
	}

	// Surface the commercetools error message when available.
	msg := string(respBody)
	var ctErr ctError
	if json.Unmarshal(respBody, &ctErr) == nil && ctErr.Message != "" {
		msg = ctErr.Message
	}
	return &HTTPError{Method: method, Path: fullURL, StatusCode: resp.StatusCode, Message: msg}
}
