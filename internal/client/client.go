// Package client provides an authenticated HTTP client for the commercetools Checkout API.
package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/commercetools/checkout-cloud-sync/internal/config"
)

// Client is an authenticated Checkout API client for a single project.
type Client struct {
	http        *http.Client
	cfg         config.ProjectConfig
	accessToken string
	tokenExpiry time.Time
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
		http: &http.Client{Timeout: 30 * time.Second},
		cfg:  cfg,
	}
	if err := c.fetchToken(context.Background()); err != nil {
		return nil, fmt.Errorf("authenticating against %s: %w", cfg.AuthURL, err)
	}
	return c, nil
}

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

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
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

func (c *Client) ensureToken(ctx context.Context) error {
	if time.Now().Before(c.tokenExpiry) {
		return nil
	}
	return c.fetchToken(ctx)
}

// baseURL returns the project-scoped API root, e.g. https://checkout.example.com/my-project.
func (c *Client) baseURL() string {
	return strings.TrimRight(c.cfg.CheckoutAPIURL, "/") + "/" + c.cfg.ProjectKey
}

// Get performs a GET and decodes the JSON response into result.
func (c *Client) Get(ctx context.Context, path string, result interface{}) error {
	return c.do(ctx, http.MethodGet, path, nil, result, http.StatusOK)
}

// Post performs a POST with a JSON body and decodes the response into result (may be nil).
func (c *Client) Post(ctx context.Context, path string, reqBody interface{}, result interface{}) error {
	return c.do(ctx, http.MethodPost, path, reqBody, result, http.StatusOK, http.StatusCreated)
}

// Delete performs a DELETE.
func (c *Client) Delete(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodDelete, path, nil, nil, http.StatusOK, http.StatusNoContent)
}

func (c *Client) do(ctx context.Context, method, path string, body interface{}, result interface{}, acceptStatus ...int) error {
	if err := c.ensureToken(ctx); err != nil {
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

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, reqBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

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
	return &HTTPError{Method: method, Path: path, StatusCode: resp.StatusCode, Message: msg}
}
