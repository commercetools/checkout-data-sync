package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/commercetools/checkout-data-sync/internal/config"
)

const validConfig = `
source:
  project_key: "src-project"
  client_id: "src-client-id"
  client_secret: "src-secret"
  auth_url: "https://auth.europe-west1.gcp.commercetools.com/oauth/token"
  checkout_api_url: "https://checkout.europe-west1.gcp.commercetools.com"
  scopes: "manage_project"
target:
  project_key: "tgt-project"
  client_id: "tgt-client-id"
  client_secret: "tgt-secret"
  auth_url: "https://auth.eu-central-1.aws.commercetools.com/oauth/token"
  checkout_api_url: "https://checkout.eu-central-1.aws.commercetools.com"
deployment_mapping:
  "source-uuid": "target-uuid"
`

func TestLoad_ValidConfig(t *testing.T) {
	path := writeTempConfig(t, validConfig)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Source.ProjectKey != "src-project" {
		t.Errorf("source.project_key = %q, want %q", cfg.Source.ProjectKey, "src-project")
	}
	if cfg.Target.ProjectKey != "tgt-project" {
		t.Errorf("target.project_key = %q, want %q", cfg.Target.ProjectKey, "tgt-project")
	}
	if cfg.Source.CheckoutAPIURL != "https://checkout.europe-west1.gcp.commercetools.com" {
		t.Errorf("source.checkout_api_url = %q", cfg.Source.CheckoutAPIURL)
	}
	if cfg.DeploymentMapping["source-uuid"] != "target-uuid" {
		t.Errorf("deployment_mapping not loaded correctly, got %v", cfg.DeploymentMapping)
	}
}

func TestLoad_DeploymentMappingDefaultsToEmpty(t *testing.T) {
	content := validConfig + "\ndeployment_mapping: {}\n"
	// overwrite the mapping with empty
	path := writeTempConfig(t, `
source:
  project_key: "s"
  client_id: "i"
  client_secret: "sec"
  auth_url: "https://auth.example.com/oauth/token"
  checkout_api_url: "https://checkout.example.com"
target:
  project_key: "t"
  client_id: "i"
  client_secret: "sec"
  auth_url: "https://auth.example.com/oauth/token"
  checkout_api_url: "https://checkout.example.com"
`)
	_ = content
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.DeploymentMapping == nil {
		t.Error("deployment_mapping should not be nil when absent from config")
	}
}

func TestLoad_MissingProjectKey(t *testing.T) {
	path := writeTempConfig(t, `
source:
  project_key: ""
  client_id: "id"
  client_secret: "secret"
  auth_url: "https://auth.example.com/oauth/token"
  checkout_api_url: "https://checkout.example.com"
target:
  project_key: "tgt"
  client_id: "id"
  client_secret: "secret"
  auth_url: "https://auth.example.com/oauth/token"
  checkout_api_url: "https://checkout.example.com"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for missing source.project_key")
	}
}

func TestLoad_MissingCheckoutURL(t *testing.T) {
	path := writeTempConfig(t, `
source:
  project_key: "src"
  client_id: "id"
  client_secret: "secret"
  auth_url: "https://auth.example.com/oauth/token"
target:
  project_key: "tgt"
  client_id: "id"
  client_secret: "secret"
  auth_url: "https://auth.example.com/oauth/token"
  checkout_api_url: "https://checkout.example.com"
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for missing source checkout/api URL")
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := config.Load("nonexistent-config-file.yml")
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	path := writeTempConfig(t, "not: valid: yaml: [{{")
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error for invalid YAML")
	}
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("writing temp config: %v", err)
	}
	return path
}

// envVars holds the full set of variables LoadFromEnv consumes. Tests use
// setEnv to apply a map and t.Cleanup to unset, isolating each test from
// any ambient environment.
var envVars = []string{
	"SOURCE_PROJECT_KEY", "SOURCE_CLIENT_ID", "SOURCE_CLIENT_SECRET",
	"SOURCE_AUTH_URL", "SOURCE_CHECKOUT_API_URL", "SOURCE_API_URL", "SOURCE_SCOPES",
	"TARGET_PROJECT_KEY", "TARGET_CLIENT_ID", "TARGET_CLIENT_SECRET",
	"TARGET_AUTH_URL", "TARGET_CHECKOUT_API_URL", "TARGET_API_URL", "TARGET_SCOPES",
	"DEPLOYMENT_MAPPING",
}

func setEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	for _, k := range envVars {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	for k, v := range vars {
		t.Setenv(k, v)
	}
}

func validEnv() map[string]string {
	return map[string]string{
		"SOURCE_PROJECT_KEY":      "src-project",
		"SOURCE_CLIENT_ID":        "src-client-id",
		"SOURCE_CLIENT_SECRET":    "src-secret",
		"SOURCE_AUTH_URL":         "https://auth.europe-west1.gcp.commercetools.com/oauth/token",
		"SOURCE_CHECKOUT_API_URL": "https://checkout.europe-west1.gcp.commercetools.com",
		"SOURCE_SCOPES":           "manage_project",
		"TARGET_PROJECT_KEY":      "tgt-project",
		"TARGET_CLIENT_ID":        "tgt-client-id",
		"TARGET_CLIENT_SECRET":    "tgt-secret",
		"TARGET_AUTH_URL":         "https://auth.eu-central-1.aws.commercetools.com/oauth/token",
		"TARGET_CHECKOUT_API_URL": "https://checkout.eu-central-1.aws.commercetools.com",
	}
}

func TestLoadFromEnv_Valid(t *testing.T) {
	env := validEnv()
	env["DEPLOYMENT_MAPPING"] = `{"source-uuid":"target-uuid"}`
	setEnv(t, env)

	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Source.ProjectKey != "src-project" {
		t.Errorf("source.project_key = %q, want %q", cfg.Source.ProjectKey, "src-project")
	}
	if cfg.Source.Scopes != "manage_project" {
		t.Errorf("source.scopes = %q, want %q", cfg.Source.Scopes, "manage_project")
	}
	if cfg.Target.CheckoutAPIURL != "https://checkout.eu-central-1.aws.commercetools.com" {
		t.Errorf("target.checkout_api_url = %q", cfg.Target.CheckoutAPIURL)
	}
	if cfg.DeploymentMapping["source-uuid"] != "target-uuid" {
		t.Errorf("deployment_mapping not parsed, got %v", cfg.DeploymentMapping)
	}
}

func TestLoadFromEnv_DeploymentMappingDefaultsToEmpty(t *testing.T) {
	setEnv(t, validEnv())

	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.DeploymentMapping == nil {
		t.Error("deployment_mapping should not be nil when env var unset")
	}
	if len(cfg.DeploymentMapping) != 0 {
		t.Errorf("deployment_mapping should be empty, got %v", cfg.DeploymentMapping)
	}
}

func TestLoadFromEnv_MissingRequired(t *testing.T) {
	cases := []string{
		"SOURCE_PROJECT_KEY",
		"SOURCE_CLIENT_ID",
		"SOURCE_CLIENT_SECRET",
		"SOURCE_AUTH_URL",
		"SOURCE_CHECKOUT_API_URL",
		"TARGET_PROJECT_KEY",
		"TARGET_CHECKOUT_API_URL",
	}
	for _, missing := range cases {
		t.Run(missing, func(t *testing.T) {
			env := validEnv()
			delete(env, missing)
			setEnv(t, env)

			if _, err := config.LoadFromEnv(); err == nil {
				t.Fatalf("expected error when %s is unset", missing)
			}
		})
	}
}

func TestLoadFromEnv_InvalidDeploymentMapping(t *testing.T) {
	env := validEnv()
	env["DEPLOYMENT_MAPPING"] = "not-json"
	setEnv(t, env)

	if _, err := config.LoadFromEnv(); err == nil {
		t.Fatal("expected error for invalid DEPLOYMENT_MAPPING JSON")
	}
}

func TestLoadFromEnv_DeploymentMappingMultipleEntries(t *testing.T) {
	env := validEnv()
	env["DEPLOYMENT_MAPPING"] = `{"source-deployment-uuid":"target-deployment-uuid", "source2": "source3"}`
	setEnv(t, env)

	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]string{
		"source-deployment-uuid": "target-deployment-uuid",
		"source2":                "source3",
	}
	if len(cfg.DeploymentMapping) != len(want) {
		t.Fatalf("deployment_mapping size = %d, want %d (got %v)", len(cfg.DeploymentMapping), len(want), cfg.DeploymentMapping)
	}
	for k, v := range want {
		if got := cfg.DeploymentMapping[k]; got != v {
			t.Errorf("deployment_mapping[%q] = %q, want %q", k, got, v)
		}
	}
}
