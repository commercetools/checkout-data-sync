package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// ProjectConfig holds configuration for a single commercetools project endpoint.
type ProjectConfig struct {
	ProjectKey     string `yaml:"project_key"`
	ClientID       string `yaml:"client_id"`
	ClientSecret   string `yaml:"client_secret"`
	AuthURL        string `yaml:"auth_url"`
	CheckoutAPIURL string `yaml:"checkout_api_url"`
	APIURL         string `yaml:"api_url"`
	Scopes         string `yaml:"scopes"`
}

// Config is the root configuration.
type Config struct {
	Source            ProjectConfig     `yaml:"source"`
	Target            ProjectConfig     `yaml:"target"`
	DeploymentMapping map[string]string `yaml:"deployment_mapping"`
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

	if cfg.DeploymentMapping == nil {
		cfg.DeploymentMapping = make(map[string]string)
	}

	return &cfg, cfg.validate()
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
			return fmt.Errorf("%s: checkout_api_url (or api_url) is required", e.name)
		}
	}
	return nil
}
