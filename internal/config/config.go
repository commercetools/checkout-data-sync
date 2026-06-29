package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// ProjectConfig holds configuration for a single commercetools project endpoint.
type ProjectConfig struct {
	ProjectKey     string `yaml:"project_key"`
	ClientID       string `yaml:"client_id"`
	ClientSecret   string `yaml:"client_secret"`
	AuthURL        string `yaml:"auth_url"`
	CheckoutAPIURL string `yaml:"checkout_api_url"`
	// ConnectAPIURL is the base URL for the Connect API (deployments).
	// When omitted, it is derived from CheckoutAPIURL by replacing the
	// "checkout." host prefix with "connect." (e.g.
	// https://checkout.eu-central-1.aws.escemo.com →
	// https://connect.eu-central-1.aws.escemo.com).
	ConnectAPIURL string `yaml:"connect_api_url"`
	Scopes        string `yaml:"scopes"`
}

// EffectiveConnectAPIURL returns ConnectAPIURL if set, otherwise derives it
// from CheckoutAPIURL by replacing the "checkout." prefix with "connect.".
func (p ProjectConfig) EffectiveConnectAPIURL() string {
	if p.ConnectAPIURL != "" {
		return p.ConnectAPIURL
	}
	return strings.Replace(p.CheckoutAPIURL, "checkout.", "connect.", 1)
}

// Config is the root configuration.
type Config struct {
	Source            ProjectConfig     `yaml:"source"`
	Target            ProjectConfig     `yaml:"target"`
	DeploymentMapping map[string]string `yaml:"deployment_mapping"`
	// Applications is an optional allowlist of application keys to migrate.
	// When empty, all source applications are migrated.
	Applications []string `yaml:"applications"`
}

// Load reads and parses the YAML config file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading %q: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing YAML: %w", err)
	}

	cfg.normalize()
	return &cfg, cfg.validate()
}

// LoadFromEnv builds a Config from environment variables. It reads, per
// project, the variables prefixed with SOURCE_ and TARGET_:
//
//	PROJECT_KEY, CLIENT_ID, CLIENT_SECRET, AUTH_URL, CHECKOUT_API_URL,
//	SCOPES (optional)
//
// DEPLOYMENT_MAPPING, if set, must be a JSON object mapping source
// deployment UUIDs to target deployment UUIDs, e.g. `{"src-uuid":"tgt-uuid"}`.
//
// APPLICATIONS, if set, must be a comma-separated list of application keys to
// migrate, e.g. `my-app,payment-only-app`. When unset all applications are migrated.
func LoadFromEnv() (*Config, error) {
	cfg := &Config{
		Source: projectFromEnv("SOURCE_"),
		Target: projectFromEnv("TARGET_"),
	}

	if raw := os.Getenv("DEPLOYMENT_MAPPING"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.DeploymentMapping); err != nil {
			return nil, fmt.Errorf("parsing DEPLOYMENT_MAPPING as JSON: %w", err)
		}
	}

	if raw := os.Getenv("APPLICATIONS"); raw != "" {
		for _, key := range strings.Split(raw, ",") {
			if key = strings.TrimSpace(key); key != "" {
				cfg.Applications = append(cfg.Applications, key)
			}
		}
	}

	cfg.normalize()
	return cfg, cfg.validate()
}

// normalize ensures optional collection fields are never nil so callers can
// range over them without nil checks.
func (c *Config) normalize() {
	if c.DeploymentMapping == nil {
		c.DeploymentMapping = make(map[string]string)
	}
	if c.Applications == nil {
		c.Applications = []string{}
	}
}

func projectFromEnv(prefix string) ProjectConfig {
	return ProjectConfig{
		ProjectKey:     os.Getenv(prefix + "PROJECT_KEY"),
		ClientID:       os.Getenv(prefix + "CLIENT_ID"),
		ClientSecret:   os.Getenv(prefix + "CLIENT_SECRET"),
		AuthURL:        os.Getenv(prefix + "AUTH_URL"),
		CheckoutAPIURL: os.Getenv(prefix + "CHECKOUT_API_URL"),
		Scopes:         os.Getenv(prefix + "SCOPES"),
	}
}

func (c *Config) validate() error {
	for _, e := range []struct {
		name string
		cfg  ProjectConfig
	}{
		{"source", c.Source},
		{"target", c.Target},
	} {
		p := e.cfg
		if p.ProjectKey == "" {
			return fmt.Errorf("%s.project_key is required", e.name)
		}
		if p.ClientID == "" {
			return fmt.Errorf("%s.client_id is required", e.name)
		}
		if p.ClientSecret == "" {
			return fmt.Errorf("%s.client_secret is required", e.name)
		}
		if p.AuthURL == "" {
			return fmt.Errorf("%s.auth_url is required", e.name)
		}
		if p.CheckoutAPIURL == "" {
			return fmt.Errorf("%s: checkout_api_url is required", e.name)
		}
	}
	return nil
}
