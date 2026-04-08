package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/commercetools/checkout-cloud-sync/internal/config"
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
