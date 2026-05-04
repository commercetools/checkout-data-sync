package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/commercetools/checkout-data-sync/internal/config"
	"github.com/commercetools/checkout-data-sync/internal/sync"
)

var (
	configFile string
	full       bool
)

var rootCmd = &cobra.Command{
	Use:   "checkout-data-sync",
	Short: "Migrate commercetools Checkout resources between cloud providers",
	Long: `checkout-data-sync migrates commercetools Checkout resources
(applications and payment-integrations) from a source project to a target project.

Without -f, runs in dry-run mode and prints what would be migrated.
With -f, performs the actual migration of both applications and payment-integrations.

When -c is omitted, configuration is read from environment variables
(SOURCE_*, TARGET_*, DEPLOYMENT_MAPPING) instead of a YAML file.

Example:
  checkout-data-sync -c config.yml        # dry-run, file-based config
  checkout-data-sync -c config.yml -f     # execute migration
  checkout-data-sync -f                   # execute, env-var config`,
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return fmt.Errorf("loading config: %w", err)
		}

		syncer, err := sync.New(cfg, os.Stdout)
		if err != nil {
			return fmt.Errorf("initializing syncer: %w", err)
		}
		// Enable progress bar output on stderr only when it's an interactive
		// TTY — otherwise (CI, redirected logs) it produces noisy escape codes.
		if term.IsTerminal(int(os.Stderr.Fd())) {
			syncer.SetProgressOutput(os.Stderr)
		}

		return syncer.Sync(cmd.Context(), full)
	},
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&configFile, "config", "c", "", "Path to config file (omit to read config from environment variables)")
	rootCmd.Flags().BoolVarP(&full, "full", "f", false, "Execute migration (omit for dry-run)")
}

// loadConfig picks the config source: a YAML file when -c is provided,
// otherwise environment variables.
func loadConfig() (*config.Config, error) {
	if configFile != "" {
		return config.Load(configFile)
	}
	return config.LoadFromEnv()
}

// Execute runs the CLI.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
