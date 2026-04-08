package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/commercetools/checkout-cloud-sync/internal/client"
	"github.com/commercetools/checkout-cloud-sync/internal/config"
)

// tokenHandler always returns a valid token response.
func tokenHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"access_token": "test-token-abc",
		"expires_in":   3600,
	})
}

func makeClient(t *testing.T, authSrvURL, apiSrvURL string) *client.Client {
	t.Helper()
	cfg := config.ProjectConfig{
		ProjectKey:     "test-project",
		ClientID:       "client-id",
		ClientSecret:   "client-secret",
		AuthURL:        authSrvURL + "/oauth/token",
		CheckoutAPIURL: apiSrvURL,
	}
	c, err := client.New(cfg)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	return c
}

func TestNew_SuccessfulAuth(t *testing.T) {
	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	cfg := config.ProjectConfig{
		ProjectKey:     "proj",
		ClientID:       "id",
		ClientSecret:   "secret",
		AuthURL:        authSrv.URL + "/oauth/token",
		CheckoutAPIURL: "https://checkout.example.com",
	}
	c, err := client.New(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestNew_AuthFailure(t *testing.T) {
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"invalid_client"}`, http.StatusUnauthorized)
	}))
	defer authSrv.Close()

	cfg := config.ProjectConfig{
		ProjectKey:     "proj",
		ClientID:       "bad",
		ClientSecret:   "bad",
		AuthURL:        authSrv.URL + "/oauth/token",
		CheckoutAPIURL: "https://checkout.example.com",
	}
	_, err := client.New(cfg)
	if err == nil {
		t.Fatal("expected error for failed auth")
	}
}

func TestGet_Success(t *testing.T) {
	type payload struct {
		Key string `json:"key"`
	}

	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "wrong method", http.StatusMethodNotAllowed)
			return
		}
		// Verify Bearer token is forwarded.
		if r.Header.Get("Authorization") != "Bearer test-token-abc" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload{Key: "my-app"})
	}))
	defer apiSrv.Close()

	c := makeClient(t, authSrv.URL, apiSrv.URL)

	var result payload
	if err := c.Get(context.Background(), "/applications/123", &result); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if result.Key != "my-app" {
		t.Errorf("key = %q, want %q", result.Key, "my-app")
	}
}

func TestGet_NotFound(t *testing.T) {
	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Application not found"})
	}))
	defer apiSrv.Close()

	c := makeClient(t, authSrv.URL, apiSrv.URL)

	var result map[string]interface{}
	err := c.Get(context.Background(), "/applications/missing", &result)
	if err == nil {
		t.Fatal("expected error for 404")
	}
}

func TestPost_Created(t *testing.T) {
	type payload struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}

	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "wrong method", http.StatusMethodNotAllowed)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			http.Error(w, "wrong content-type", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(payload{ID: "new-id", Key: "new-key"})
	}))
	defer apiSrv.Close()

	c := makeClient(t, authSrv.URL, apiSrv.URL)

	var result payload
	if err := c.Post(context.Background(), "/applications", map[string]string{"key": "new-key"}, &result); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if result.ID != "new-id" {
		t.Errorf("id = %q, want %q", result.ID, "new-id")
	}
}

func TestDelete_Success(t *testing.T) {
	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			http.Error(w, "wrong method", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer apiSrv.Close()

	c := makeClient(t, authSrv.URL, apiSrv.URL)
	if err := c.Delete(context.Background(), "/applications/123?version=1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestGet_CtErrorMessage(t *testing.T) {
	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"InvalidInput","errors":[{"code":"InvalidInput","message":"key is invalid"}]}`))
	}))
	defer apiSrv.Close()

	c := makeClient(t, authSrv.URL, apiSrv.URL)
	err := c.Get(context.Background(), "/applications", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if got := err.Error(); got == "" {
		t.Error("expected non-empty error message")
	}
}
