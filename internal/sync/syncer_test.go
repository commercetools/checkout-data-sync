package sync_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/commercetools/checkout-data-sync/internal/config"
	"github.com/commercetools/checkout-data-sync/internal/sync"
)

// ---- helpers -----------------------------------------------------------------

// tokenHandler always returns a valid token.
func tokenHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"access_token": "tok",
		"expires_in":   3600,
	})
}

// jsonResp writes a JSON body with the given status code.
func jsonResp(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// notFoundResp returns a 404 in commercetools error format.
func notFoundResp(w http.ResponseWriter) {
	jsonResp(w, http.StatusNotFound, map[string]string{"message": "The Resource with ID '' was not found."})
}

// buildSyncer wires up two fake API servers and returns a Syncer plus the output buffer.
func buildSyncer(t *testing.T, srcHandler, tgtHandler http.HandlerFunc) (*sync.Syncer, *bytes.Buffer) {
	t.Helper()

	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	t.Cleanup(authSrv.Close)

	srcSrv := httptest.NewServer(srcHandler)
	t.Cleanup(srcSrv.Close)

	tgtSrv := httptest.NewServer(tgtHandler)
	t.Cleanup(tgtSrv.Close)

	cfg := &config.Config{
		Source: config.ProjectConfig{
			ProjectKey:     "src",
			ClientID:       "id",
			ClientSecret:   "sec",
			AuthURL:        authSrv.URL + "/oauth/token",
			CheckoutAPIURL: srcSrv.URL,
		},
		Target: config.ProjectConfig{
			ProjectKey:     "tgt",
			ClientID:       "id",
			ClientSecret:   "sec",
			AuthURL:        authSrv.URL + "/oauth/token",
			CheckoutAPIURL: tgtSrv.URL,
		},
		DeploymentMapping: map[string]string{},
	}

	var buf bytes.Buffer
	s, err := sync.New(cfg, &buf)
	if err != nil {
		t.Fatalf("sync.New: %v", err)
	}
	return s, &buf
}

// ---- Application unit tests --------------------------------------------------

func TestApplicationDraftFrom_PreservesAllFields(t *testing.T) {
	app := sync.Application{
		ID:                     "src-id",
		Version:                3,
		Key:                    "my-app",
		Name:                   "My App",
		Mode:                   "CompleteFlow",
		Status:                 "Active",
		Description:            sync.LocalizedString{"en": "Desc"},
		Logo:                   &sync.ApplicationLogo{URL: "https://logo.example.com/img.svg"},
		Countries:              []string{"DE", "FR"},
		AllowedOrigins:         &sync.AllowedOrigins{AllowAll: false, Origins: []string{"https://demo.com"}},
		PaymentsConfiguration:  &sync.PaymentsConfiguration{PaymentReturnURL: "https://demo.com/return", ActivePaymentComponentType: "Component"},
		DiscountsConfiguration: &sync.DiscountsConfiguration{AllowDiscounts: true},
		Agreements: []sync.ApplicationAgreement{
			{ID: "ag-1", Name: "terms", Type: "MandatoryCheckbox", Status: "Active", Text: sync.LocalizedString{"en": "I agree"}},
		},
	}

	draft := sync.ApplicationDraftFrom(app)

	if draft.Key != "my-app" {
		t.Errorf("key = %q", draft.Key)
	}
	if draft.Mode != "CompleteFlow" {
		t.Errorf("mode = %q", draft.Mode)
	}
	if len(draft.Agreements) != 1 {
		t.Fatalf("agreements len = %d, want 1", len(draft.Agreements))
	}
	if draft.Agreements[0].Name != "terms" {
		t.Errorf("agreement name = %q", draft.Agreements[0].Name)
	}
	// ApplicationAgreementDraft intentionally has no ID field, so server-assigned IDs
	// are never included in creation drafts — this is enforced at compile time.
}

func TestBuildApplicationUpdateActions_NoChange(t *testing.T) {
	app := &sync.Application{Key: "k", Name: "N", Status: "Active", Mode: "CompleteFlow"}
	actions := sync.BuildApplicationUpdateActions(app, app)
	if len(actions) != 0 {
		t.Errorf("expected 0 actions for identical apps, got %d", len(actions))
	}
}

func TestBuildApplicationUpdateActions_NameChange(t *testing.T) {
	src := &sync.Application{Key: "k", Name: "New Name", Status: "Active"}
	tgt := &sync.Application{Key: "k", Name: "Old Name", Status: "Active"}
	actions := sync.BuildApplicationUpdateActions(src, tgt)
	if len(actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(actions))
	}
	if actions[0]["action"] != "setName" {
		t.Errorf("action = %q, want setName", actions[0]["action"])
	}
	if actions[0]["name"] != "New Name" {
		t.Errorf("name = %q, want New Name", actions[0]["name"])
	}
}

func TestBuildApplicationUpdateActions_MultipleChanges(t *testing.T) {
	src := &sync.Application{
		Key:       "k",
		Name:      "New Name",
		Status:    "Active",
		Countries: []string{"DE"},
	}
	tgt := &sync.Application{
		Key:       "k",
		Name:      "Old Name",
		Status:    "Inactive",
		Countries: []string{"FR"},
	}
	actions := sync.BuildApplicationUpdateActions(src, tgt)
	actionNames := make(map[string]bool)
	for _, a := range actions {
		actionNames[fmt.Sprint(a["action"])] = true
	}
	for _, want := range []string{"setName", "setStatus", "setCountries"} {
		if !actionNames[want] {
			t.Errorf("expected action %q in result %v", want, actionNames)
		}
	}
}

func TestBuildApplicationUpdateActions_AgreementAdd(t *testing.T) {
	src := &sync.Application{
		Key: "k",
		Agreements: []sync.ApplicationAgreement{
			{ID: "s1", Name: "terms", Type: "MandatoryCheckbox", Status: "Active", Text: sync.LocalizedString{"en": "I agree"}},
		},
	}
	tgt := &sync.Application{Key: "k"}

	actions := sync.BuildApplicationUpdateActions(src, tgt)
	if len(actions) != 1 || actions[0]["action"] != "addAgreement" {
		t.Errorf("expected addAgreement, got %v", actions)
	}
}

func TestBuildApplicationUpdateActions_AgreementFieldUpdates(t *testing.T) {
	src := &sync.Application{
		Key: "k",
		Agreements: []sync.ApplicationAgreement{
			{Name: "terms", Type: "MandatoryCheckbox", Status: "Active", Text: sync.LocalizedString{"en": "new text"}},
		},
	}
	tgt := &sync.Application{
		Key: "k",
		Agreements: []sync.ApplicationAgreement{
			{ID: "t1", Name: "terms", Type: "Text", Status: "Inactive", Text: sync.LocalizedString{"en": "old text"}},
		},
	}

	actions := sync.BuildApplicationUpdateActions(src, tgt)

	actionNames := make(map[string]bool)
	for _, a := range actions {
		actionNames[fmt.Sprint(a["action"])] = true
		// Each action must carry the target agreement ID.
		if id, ok := a["agreementId"]; ok && id != "t1" {
			t.Errorf("agreementId = %v, want t1", id)
		}
	}
	for _, want := range []string{"setAgreementType", "setAgreementStatus", "setAgreementText"} {
		if !actionNames[want] {
			t.Errorf("expected action %q, got %v", want, actionNames)
		}
	}
	// Name did not change — no setAgreementName expected.
	if actionNames["setAgreementName"] {
		t.Error("unexpected setAgreementName action when name is unchanged")
	}
}

func TestBuildApplicationUpdateActions_AgreementNameChange(t *testing.T) {
	src := &sync.Application{
		Key: "k",
		Agreements: []sync.ApplicationAgreement{
			{Name: "new-terms", Type: "MandatoryCheckbox", Status: "Active"},
		},
	}
	tgt := &sync.Application{
		Key: "k",
		Agreements: []sync.ApplicationAgreement{
			{ID: "t1", Name: "old-terms", Type: "MandatoryCheckbox", Status: "Active"},
		},
	}

	// Name differs → source agreement is treated as a different agreement (no name match).
	// Expect: removeAgreement for old-terms + addAgreement for new-terms.
	actions := sync.BuildApplicationUpdateActions(src, tgt)
	actionNames := make(map[string]bool)
	for _, a := range actions {
		actionNames[fmt.Sprint(a["action"])] = true
	}
	if !actionNames["addAgreement"] {
		t.Error("expected addAgreement for new name")
	}
	if !actionNames["removeAgreement"] {
		t.Error("expected removeAgreement for old name")
	}
}

func TestBuildApplicationUpdateActions_AgreementUnchanged(t *testing.T) {
	ag := sync.ApplicationAgreement{ID: "t1", Name: "terms", Type: "MandatoryCheckbox", Status: "Active", Text: sync.LocalizedString{"en": "text"}}
	src := &sync.Application{Key: "k", Agreements: []sync.ApplicationAgreement{ag}}
	tgt := &sync.Application{Key: "k", Agreements: []sync.ApplicationAgreement{ag}}

	actions := sync.BuildApplicationUpdateActions(src, tgt)
	for _, a := range actions {
		if name := fmt.Sprint(a["action"]); name == "setAgreementName" || name == "setAgreementType" ||
			name == "setAgreementStatus" || name == "setAgreementText" {
			t.Errorf("unexpected agreement action %q when agreement is unchanged", name)
		}
	}
}

func TestBuildApplicationUpdateActions_AgreementRemove(t *testing.T) {
	src := &sync.Application{Key: "k"}
	tgt := &sync.Application{
		Key: "k",
		Agreements: []sync.ApplicationAgreement{
			{ID: "t1", Name: "old-terms", Type: "MandatoryCheckbox", Status: "Active"},
		},
	}

	actions := sync.BuildApplicationUpdateActions(src, tgt)
	if len(actions) != 1 || actions[0]["action"] != "removeAgreement" {
		t.Errorf("expected removeAgreement, got %v", actions)
	}
	if actions[0]["agreementId"] != "t1" {
		t.Errorf("agreementId = %v, want t1", actions[0]["agreementId"])
	}
}

// ---- Payment Integration unit tests -----------------------------------------

func TestDeriveKey_Basic(t *testing.T) {
	cases := []struct {
		id   string
		name string
		want string
	}{
		{"abc-123", "Credit Card via Adyen", "abc-123-credit-card-via-adyen"},
		{"abc-123", "PayPal", "abc-123-paypal"},
		{"abc-123", "Apple Pay (Express)", "abc-123-apple-pay-express"},
		{"abc-123", "My--Service!", "abc-123-my-service"},
		// Two PIs with the same name get different keys because IDs differ.
		{"id-001", "Shared Name", "id-001-shared-name"},
		{"id-002", "Shared Name", "id-002-shared-name"},
	}
	for _, tc := range cases {
		got := sync.DeriveKey(tc.id, tc.name)
		if got != tc.want {
			t.Errorf("DeriveKey(%q, %q) = %q, want %q", tc.id, tc.name, got, tc.want)
		}
	}
}

func TestPaymentIntegrationDraftFrom_TranslatesAppID(t *testing.T) {
	src := sync.PaymentIntegration{
		Key:                 "pi-key",
		Type:                "card",
		Name:                "Credit Card",
		Application:         sync.Reference{ID: "src-app-id", TypeID: "application"},
		ConnectorDeployment: &sync.Reference{ID: "src-dep-id", TypeID: "deployment"},
	}
	mapping := map[string]string{"src-dep-id": "tgt-dep-id"}

	draft := sync.PaymentIntegrationDraftFrom(src, "tgt-app-id", mapping)

	if draft.Application.ID != "tgt-app-id" {
		t.Errorf("application.id = %q, want tgt-app-id", draft.Application.ID)
	}
	if draft.ConnectorDeployment == nil {
		t.Fatal("connectorDeployment is nil")
	}
	if draft.ConnectorDeployment.ID != "tgt-dep-id" {
		t.Errorf("connectorDeployment.id = %q, want tgt-dep-id", draft.ConnectorDeployment.ID)
	}
}

func TestPaymentIntegrationDraftFrom_NoKeyDerives(t *testing.T) {
	src := sync.PaymentIntegration{
		Type:        "card",
		Name:        "Credit Card via Adyen",
		Application: sync.Reference{ID: "src-app-id", TypeID: "application"},
	}
	draft := sync.PaymentIntegrationDraftFrom(src, "tgt-app-id", nil)
	if draft.Key != "credit-card-via-adyen" {
		t.Errorf("derived key = %q, want credit-card-via-adyen", draft.Key)
	}
}

func TestBuildPaymentIntegrationUpdateActions_NoChange(t *testing.T) {
	pi := sync.PaymentIntegration{Key: "k", Name: "N", Status: "Active", Type: "card"}
	actions := sync.BuildPaymentIntegrationUpdateActions(pi, pi, nil)
	if len(actions) != 0 {
		t.Errorf("expected 0 actions, got %d", len(actions))
	}
}

func TestBuildPaymentIntegrationUpdateActions_StatusChange(t *testing.T) {
	src := sync.PaymentIntegration{Key: "k", Status: "Active", Type: "card"}
	tgt := sync.PaymentIntegration{Key: "k", Status: "Inactive", Type: "card"}
	actions := sync.BuildPaymentIntegrationUpdateActions(src, tgt, nil)
	if len(actions) != 1 || actions[0]["action"] != "setStatus" {
		t.Errorf("expected setStatus, got %v", actions)
	}
}

func TestBuildPaymentIntegrationUpdateActions_DeploymentMapping(t *testing.T) {
	src := sync.PaymentIntegration{
		Key:                 "k",
		ConnectorDeployment: &sync.Reference{ID: "src-dep", TypeID: "deployment"},
	}
	tgt := sync.PaymentIntegration{
		Key:                 "k",
		ConnectorDeployment: &sync.Reference{ID: "old-dep", TypeID: "deployment"},
	}
	mapping := map[string]string{"src-dep": "tgt-dep"}
	actions := sync.BuildPaymentIntegrationUpdateActions(src, tgt, mapping)
	found := false
	for _, a := range actions {
		if a["action"] == "setConnectorDeployment" {
			found = true
			dep, ok := a["connectorDeployment"].(sync.Reference)
			if !ok || dep.ID != "tgt-dep" {
				t.Errorf("connectorDeployment.id = %v, want tgt-dep", a["connectorDeployment"])
			}
		}
	}
	if !found {
		t.Error("expected setConnectorDeployment action")
	}
}

// ---- Integration tests (end-to-end with mock HTTP) ---------------------------

// makeApp creates a minimal Application for testing.
func makeApp(id, key, version int) sync.Application {
	return sync.Application{
		ID:      fmt.Sprintf("app-%d", id),
		Version: version,
		Key:     fmt.Sprintf("app-key-%d", id),
		Name:    fmt.Sprintf("App %d", id),
		Mode:    "CompleteFlow",
		Status:  "Active",
	}
}

// makePI creates a minimal PaymentIntegration for testing.
func makePI(id int, appID string) sync.PaymentIntegration {
	return sync.PaymentIntegration{
		ID:          fmt.Sprintf("pi-%d", id),
		Version:     1,
		Key:         fmt.Sprintf("pi-key-%d", id),
		Name:        fmt.Sprintf("PI %d", id),
		Type:        "card",
		Status:      "Active",
		Application: sync.Reference{ID: appID, TypeID: "application"},
	}
}

func TestSync_DryRun_CreateAll(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	srcPI := makePI(1, srcApp.ID)

	// Source handler: returns one app and one PI.
	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications") && r.Method == http.MethodGet && !strings.Contains(r.URL.Path, "key="):
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations") && r.Method == http.MethodGet && !strings.Contains(r.URL.Path, "key="):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{srcPI}})
		default:
			notFoundResp(w)
		}
	})

	// Target handler: returns empty lists for listing calls, 404 for everything else.
	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	if err := s.Sync(context.Background(), false /* dry-run */); err != nil {
		t.Fatalf("Sync dry-run: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "[CREATE] application") {
		t.Errorf("expected CREATE application in dry-run output:\n%s", out)
	}
	if !strings.Contains(out, "[CREATE] payment integration") {
		t.Errorf("expected CREATE payment integration in dry-run output:\n%s", out)
	}
	if strings.Contains(out, "→ created") {
		t.Errorf("dry-run must not show created confirmation:\n%s", out)
	}
}

func TestSync_Force_CreateApplication(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	createdApp := srcApp
	createdApp.ID = "tgt-app-new"

	created := false

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/applications") && r.Method == http.MethodPost:
			created = true
			jsonResp(w, http.StatusCreated, createdApp)
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	if err := s.Sync(context.Background(), true /* force */); err != nil {
		t.Fatalf("Sync force: %v", err)
	}

	if !created {
		t.Error("expected POST to target applications")
	}
	if !strings.Contains(buf.String(), "→ created") {
		t.Errorf("expected created confirmation in output:\n%s", buf.String())
	}
}

func TestSync_Force_UpdateApplication(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	srcApp.Name = "Updated Name"

	tgtApp := makeApp(1, 1, 2) // same key, different name, version 2
	tgtApp.ID = "tgt-app-1"
	tgtApp.Name = "Old Name"

	updated := false

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{tgtApp}})
		case strings.Contains(r.URL.Path, "/applications/tgt-app-1") && r.Method == http.MethodPost:
			updated = true
			tgtApp.Version = 3
			jsonResp(w, http.StatusOK, tgtApp)
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, _ := buildSyncer(t, srcHandler, tgtHandler)
	if err := s.Sync(context.Background(), true); err != nil {
		t.Fatalf("Sync force: %v", err)
	}

	if !updated {
		t.Error("expected POST to update target application")
	}
}

func TestSync_Force_SkipsApplicationWhenUpToDate(t *testing.T) {
	app := makeApp(1, 1, 1)

	postCalled := false

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{app}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			// Return identical application so syncer finds no diffs.
			tgtApp := app
			tgtApp.ID = "tgt-id"
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{tgtApp}})
		case strings.Contains(r.URL.Path, "/applications") && r.Method == http.MethodPost:
			postCalled = true
			jsonResp(w, http.StatusOK, app)
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	if err := s.Sync(context.Background(), true); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if postCalled {
		t.Error("must not POST when application is already up to date")
	}
	if !strings.Contains(buf.String(), "[SKIP]") {
		t.Errorf("expected SKIP in output:\n%s", buf.String())
	}
}

func TestSync_Force_CreatePaymentIntegration_WithDeploymentMapping(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	tgtApp := srcApp
	tgtApp.ID = "tgt-app-1"

	srcPI := makePI(1, srcApp.ID)
	srcPI.ConnectorDeployment = &sync.Reference{ID: "src-dep-uuid", TypeID: "deployment"}

	piCreated := false
	var capturedDraft sync.PaymentIntegrationDraft

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations") && !strings.Contains(r.URL.Path, "key="):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{srcPI}})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{tgtApp}})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			// Return empty list so the new pre-fetch logic finds no existing PIs.
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodPost:
			piCreated = true
			_ = json.NewDecoder(r.Body).Decode(&capturedDraft)
			created := srcPI
			created.ID = "tgt-pi-1"
			jsonResp(w, http.StatusCreated, created)
		default:
			notFoundResp(w)
		}
	})

	cfg := &config.Config{
		Source: config.ProjectConfig{},
		Target: config.ProjectConfig{},
		DeploymentMapping: map[string]string{
			"src-dep-uuid": "tgt-dep-uuid",
		},
	}

	authSrv := httptest.NewServer(http.HandlerFunc(tokenHandler))
	defer authSrv.Close()

	srcSrv := httptest.NewServer(srcHandler)
	defer srcSrv.Close()
	tgtSrv := httptest.NewServer(tgtHandler)
	defer tgtSrv.Close()

	cfg.Source = config.ProjectConfig{
		ProjectKey:     "src",
		ClientID:       "id",
		ClientSecret:   "sec",
		AuthURL:        authSrv.URL + "/oauth/token",
		CheckoutAPIURL: srcSrv.URL,
	}
	cfg.Target = config.ProjectConfig{
		ProjectKey:     "tgt",
		ClientID:       "id",
		ClientSecret:   "sec",
		AuthURL:        authSrv.URL + "/oauth/token",
		CheckoutAPIURL: tgtSrv.URL,
	}

	var buf bytes.Buffer
	s, err := sync.New(cfg, &buf)
	if err != nil {
		t.Fatalf("sync.New: %v", err)
	}

	if err := s.Sync(context.Background(), true); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if !piCreated {
		t.Fatal("expected payment integration to be created in target")
	}
	if capturedDraft.Application.ID != "tgt-app-1" {
		t.Errorf("application.id = %q, want tgt-app-1", capturedDraft.Application.ID)
	}
	if capturedDraft.ConnectorDeployment == nil {
		t.Fatal("connectorDeployment must not be nil")
	}
	if capturedDraft.ConnectorDeployment.ID != "tgt-dep-uuid" {
		t.Errorf("connectorDeployment.id = %q, want tgt-dep-uuid", capturedDraft.ConnectorDeployment.ID)
	}
}

func TestSync_MissingDeploymentMapping_SkipsWithError(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	tgtApp := srcApp
	tgtApp.ID = "tgt-app-1"

	// PI has a connectorDeployment but the config has no entry for it.
	srcPI := makePI(1, srcApp.ID)
	srcPI.ConnectorDeployment = &sync.Reference{ID: "unmapped-dep-uuid", TypeID: "deployment"}

	piCreated := false

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications"):
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{srcPI}})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{tgtApp}})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			// Return empty list for the pre-fetch step.
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodPost:
			piCreated = true
			jsonResp(w, http.StatusCreated, srcPI)
		default:
			notFoundResp(w)
		}
	})

	// buildSyncer uses empty deployment_mapping by default.
	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	err := s.Sync(context.Background(), true)

	// Sync should return an error because the deployment is unmapped.
	if err == nil {
		t.Fatal("expected error for unmapped connectorDeployment, got nil")
	}
	if piCreated {
		t.Error("must not create payment integration when deployment mapping is missing")
	}
	out := buf.String()
	if !strings.Contains(out, "unmapped-dep-uuid") {
		t.Errorf("error output should mention the unmapped deployment ID:\n%s", out)
	}
	if !strings.Contains(out, "deployment_mapping") {
		t.Errorf("error output should mention deployment_mapping in config:\n%s", out)
	}
}

func TestSync_OutputContainsSummary(t *testing.T) {
	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications"):
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})
	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	_ = s.Sync(context.Background(), false)

	out := buf.String()
	if !strings.Contains(out, "Applications:") {
		t.Errorf("output missing 'Applications:' summary:\n%s", out)
	}
	if !strings.Contains(out, "Payment integrations:") {
		t.Errorf("output missing 'Payment integrations:' summary:\n%s", out)
	}
	// Metrics block is emitted by writeMetricsSummary at end of Sync.
	for _, want := range []string{"source HTTP metrics", "target HTTP metrics", "latency p50"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing metrics fragment %q:\n%s", want, out)
		}
	}
}

// ---- IndexPaymentIntegrations / MatchTargetPI unit tests ---------------------

func TestIndexPaymentIntegrations_ByKey(t *testing.T) {
	pis := []sync.PaymentIntegration{
		{ID: "1", Key: "key-a", Name: "A"},
		{ID: "2", Key: "key-b", Name: "B"},
	}
	byKey, _ := sync.IndexPaymentIntegrations(pis)
	if byKey["key-a"] == nil || byKey["key-a"].ID != "1" {
		t.Errorf("expected key-a → id 1, got %v", byKey["key-a"])
	}
}

func TestIndexPaymentIntegrations_DuplicateNameExcluded(t *testing.T) {
	pis := []sync.PaymentIntegration{
		{ID: "1", Key: "k1", Name: "Same Name"},
		{ID: "2", Key: "k2", Name: "Same Name"},
	}
	_, byName := sync.IndexPaymentIntegrations(pis)
	if byName["Same Name"] != nil {
		t.Error("duplicate name must be excluded from name index to prevent ambiguous match")
	}
}

func TestIndexPaymentIntegrations_UniqueNameIndexed(t *testing.T) {
	pis := []sync.PaymentIntegration{
		{ID: "1", Key: "k1", Name: "Unique"},
	}
	_, byName := sync.IndexPaymentIntegrations(pis)
	if byName["Unique"] == nil || byName["Unique"].ID != "1" {
		t.Errorf("expected Unique → id 1, got %v", byName["Unique"])
	}
}

func TestMatchTargetPI_ExactKeyMatch(t *testing.T) {
	pi := &sync.PaymentIntegration{ID: "1", Key: "my-key", Name: "My PI"}
	byKey := map[string]*sync.PaymentIntegration{"my-key": pi}
	byName := map[string]*sync.PaymentIntegration{"My PI": pi}

	got, keyChanged := sync.MatchTargetPI("my-key", "My PI", byKey, byName)
	if got == nil || got.ID != "1" {
		t.Errorf("expected match, got %v", got)
	}
	if keyChanged {
		t.Error("keyChanged must be false on exact key match")
	}
}

func TestMatchTargetPI_NameFallback_KeyChanged(t *testing.T) {
	pi := &sync.PaymentIntegration{ID: "1", Key: "old-key", Name: "My PI"}
	byKey := map[string]*sync.PaymentIntegration{"old-key": pi}
	byName := map[string]*sync.PaymentIntegration{"My PI": pi}

	got, keyChanged := sync.MatchTargetPI("new-key", "My PI", byKey, byName)
	if got == nil || got.ID != "1" {
		t.Errorf("expected name-based match, got %v", got)
	}
	if !keyChanged {
		t.Error("keyChanged must be true when matched by name")
	}
}

func TestMatchTargetPI_NoMatch(t *testing.T) {
	byKey := map[string]*sync.PaymentIntegration{}
	byName := map[string]*sync.PaymentIntegration{}

	got, keyChanged := sync.MatchTargetPI("missing-key", "Missing Name", byKey, byName)
	if got != nil {
		t.Errorf("expected nil, got %v", got)
	}
	if keyChanged {
		t.Error("keyChanged must be false when no match")
	}
}

// ---- Integration test for key-change sync scenario ---------------------------

func TestSync_Force_KeyChanged_UsesSetKey(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	tgtApp := srcApp
	tgtApp.ID = "tgt-app-1"

	// Source PI has a new key; target PI still has the old key but same name.
	srcPI := makePI(1, srcApp.ID)
	srcPI.Key = "pi-key-new"
	srcPI.Name = "PI 1"

	tgtPI := makePI(1, tgtApp.ID)
	tgtPI.ID = "tgt-pi-1"
	tgtPI.Key = "pi-key-old"
	tgtPI.Name = "PI 1"

	var updateCalled bool
	var capturedBody sync.UpdateRequest

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications"):
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{srcPI}})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{tgtApp}})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			// Return the target PI with the old key.
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{tgtPI}})
		case strings.Contains(r.URL.Path, "/payment-integrations/tgt-pi-1") && r.Method == http.MethodPost:
			updateCalled = true
			_ = json.NewDecoder(r.Body).Decode(&capturedBody)
			tgtPI.Key = "pi-key-new"
			jsonResp(w, http.StatusOK, tgtPI)
		default:
			notFoundResp(w)
		}
	})

	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	if err := s.Sync(context.Background(), true); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	if !updateCalled {
		t.Fatal("expected POST to update the existing payment integration")
	}

	// The first action must be setKey.
	if len(capturedBody.Actions) == 0 {
		t.Fatal("expected at least one update action")
	}
	firstAction := capturedBody.Actions[0]
	if firstAction["action"] != "setKey" {
		t.Errorf("first action = %q, want setKey", firstAction["action"])
	}
	if firstAction["key"] != "pi-key-new" {
		t.Errorf("setKey.key = %q, want pi-key-new", firstAction["key"])
	}

	out := buf.String()
	if !strings.Contains(out, "[UPDATE]") {
		t.Errorf("expected [UPDATE] in output, got:\n%s", out)
	}
	if strings.Contains(out, "[CREATE]") {
		t.Errorf("must not CREATE when key changed — should UPDATE:\n%s", out)
	}
}

// TestSync_ParallelListing verifies that source and target list calls run
// concurrently within each phase. Each list handler sleeps for a fixed
// duration; wall-clock time must be closer to one hold than two.
func TestSync_ParallelListing(t *testing.T) {
	const holdTime = 120 * time.Millisecond

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			time.Sleep(holdTime)
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.HasSuffix(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			time.Sleep(holdTime)
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})
	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			time.Sleep(holdTime)
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.HasSuffix(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			time.Sleep(holdTime)
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, _ := buildSyncer(t, srcHandler, tgtHandler)

	start := time.Now()
	if err := s.Sync(context.Background(), false); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	elapsed := time.Since(start)

	// Two phases × two list calls = 4 × holdTime if sequential.
	// Parallel listing within each phase = 2 × holdTime.
	// Allow headroom for scheduling overhead.
	sequential := 4 * holdTime
	parallel := 2 * holdTime
	if elapsed > sequential-holdTime/2 {
		t.Errorf("Sync took %v with %d list calls × %v each; expected parallel listing near %v, sequential would be %v",
			elapsed, 4, holdTime, parallel, sequential)
	}
}

// TestSync_Force_ParallelCreates verifies that multiple application creates
// execute concurrently rather than sequentially. Each create handler sleeps for
// a fixed duration; wall-clock time must be closer to one hold than N×hold.
func TestSync_Force_ParallelCreates(t *testing.T) {
	const numApps = 8
	const holdTime = 80 * time.Millisecond

	srcApps := make([]sync.Application, numApps)
	for i := 0; i < numApps; i++ {
		srcApps[i] = makeApp(i+1, i+1, 1)
	}

	var inFlight int32
	var maxInFlight int32

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: numApps, Total: numApps, Results: srcApps})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 0, Total: 0})
		case strings.Contains(r.URL.Path, "/applications") && r.Method == http.MethodPost:
			// Track peak concurrency while handler is held.
			cur := atomic.AddInt32(&inFlight, 1)
			for {
				m := atomic.LoadInt32(&maxInFlight)
				if cur <= m || atomic.CompareAndSwapInt32(&maxInFlight, m, cur) {
					break
				}
			}
			time.Sleep(holdTime)
			atomic.AddInt32(&inFlight, -1)
			var draft sync.ApplicationDraft
			_ = json.NewDecoder(r.Body).Decode(&draft)
			jsonResp(w, http.StatusCreated, sync.Application{ID: "tgt-" + draft.Key, Key: draft.Key, Version: 1})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 0, Total: 0})
		default:
			notFoundResp(w)
		}
	})

	s, _ := buildSyncer(t, srcHandler, tgtHandler)

	start := time.Now()
	if err := s.Sync(context.Background(), true /* force */); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	elapsed := time.Since(start)

	// Sequential execution would take numApps × holdTime. Allow a generous
	// ceiling of half that (the pool should be wider than 2).
	sequential := time.Duration(numApps) * holdTime
	if elapsed > sequential/2 {
		t.Errorf("sync took %v with hold %v × %d apps; expected concurrent execution to finish well under %v",
			elapsed, holdTime, numApps, sequential/2)
	}
	// Peak concurrency must exceed 1 to prove the pool actually parallelised work.
	if atomic.LoadInt32(&maxInFlight) < 2 {
		t.Errorf("maxInFlight = %d; expected > 1 to prove concurrent execution", maxInFlight)
	}
}

func TestSync_DryRun_KeyChanged_ShowsUpdate(t *testing.T) {
	srcApp := makeApp(1, 1, 1)
	tgtApp := srcApp
	tgtApp.ID = "tgt-app-1"

	srcPI := makePI(1, srcApp.ID)
	srcPI.Key = "pi-key-new"
	srcPI.Name = "PI 1"

	tgtPI := makePI(1, tgtApp.ID)
	tgtPI.ID = "tgt-pi-1"
	tgtPI.Key = "pi-key-old"
	tgtPI.Name = "PI 1"

	srcHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/src/applications"):
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{srcApp}})
		case strings.Contains(r.URL.Path, "/src/payment-integrations"):
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{srcPI}})
		default:
			notFoundResp(w)
		}
	})

	tgtHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.ApplicationsPage{Count: 1, Total: 1, Results: []sync.Application{tgtApp}})
		case strings.Contains(r.URL.Path, "/payment-integrations") && r.Method == http.MethodGet:
			jsonResp(w, http.StatusOK, sync.PaymentIntegrationsPage{Count: 1, Total: 1, Results: []sync.PaymentIntegration{tgtPI}})
		default:
			notFoundResp(w)
		}
	})

	s, buf := buildSyncer(t, srcHandler, tgtHandler)
	if err := s.Sync(context.Background(), false /* dry-run */); err != nil {
		t.Fatalf("Sync dry-run: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "[UPDATE]") {
		t.Errorf("dry-run must show [UPDATE] for key-changed PI:\n%s", out)
	}
	if strings.Contains(out, "[CREATE]") {
		t.Errorf("dry-run must not show [CREATE] for key-changed PI:\n%s", out)
	}
}
