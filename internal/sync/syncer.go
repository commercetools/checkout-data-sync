package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/commercetools/checkout-cloud-sync/internal/client"
	"github.com/commercetools/checkout-cloud-sync/internal/config"
)

type apiClient interface {
	Get(ctx context.Context, path string, result interface{}) error
	Post(ctx context.Context, path string, body interface{}, result interface{}) error
	Delete(ctx context.Context, path string) error
}

type Syncer struct {
	source apiClient
	target apiClient
	cfg    *config.Config
	out    io.Writer
}

// New creates a Syncer, authenticating against both projects immediately.
func New(cfg *config.Config, out io.Writer) (*Syncer, error) {
	src, err := client.New(cfg.Source)
	if err != nil {
		return nil, fmt.Errorf("source: %w", err)
	}
	tgt, err := client.New(cfg.Target)
	if err != nil {
		return nil, fmt.Errorf("target: %w", err)
	}
	return &Syncer{source: src, target: tgt, cfg: cfg, out: out}, nil
}

// Sync compares source and target resources and either prints a plan (dry-run)
// or executes the migration (force=true).
func (s *Syncer) Sync(ctx context.Context, full bool) error {
	if !full {
		s.printf("\n=== DRY RUN — pass -f to execute ===\n\n")
	} else {
		s.printf("\n=== MIGRATING resources (source → target) ===\n\n")
	}

	// Step 1: Applications
	appIDMap, appErr := s.syncApplications(ctx, full)
	if appErr != nil {
		// Non-fatal: keep going so we report all errors at the end.
		s.printf("ERROR during application sync: %v\n", appErr)
	}

	// Step 2: Payment integrations (depends on appIDMap for ID translation)
	piErr := s.syncPaymentIntegrations(ctx, full, appIDMap)
	if piErr != nil {
		s.printf("ERROR during payment-integration sync: %v\n", piErr)
	}

	if appErr != nil || piErr != nil {
		return fmt.Errorf("sync completed with errors (see output above)")
	}
	return nil
}

// syncApplications fetches source apps, compares against target, and creates/updates.
// Returns a map of sourceAppID → targetAppID for downstream use.
func (s *Syncer) syncApplications(ctx context.Context, full bool) (map[string]string, error) {
	s.printf("--- Applications ---\n")

	srcApps, err := listAllApplications(ctx, s.source)
	if err != nil {
		return nil, fmt.Errorf("fetching source applications: %w", err)
	}
	s.printf("Found %d application(s) in source project %q\n\n", len(srcApps), s.cfg.Source.ProjectKey)

	appIDMap := make(map[string]string, len(srcApps))
	var errs []error

	created, updated, skipped := 0, 0, 0

	for _, src := range srcApps {
		src := src

		tgt, err := getApplicationByKey(ctx, s.target, src.Key)
		if err != nil {
			errs = append(errs, fmt.Errorf("application %q: lookup failed: %w", src.Key, err))
			skipped++
			continue
		}

		if tgt == nil {
			// Application does not exist in target — create it.
			s.printf("  [CREATE] application %q\n", src.Key)
			if full {
				created_, cerr := createApplication(ctx, s.target, ApplicationDraftFrom(src))
				if cerr != nil {
					errs = append(errs, fmt.Errorf("application %q: %w", src.Key, cerr))
					skipped++
					continue
				}
				appIDMap[src.ID] = created_.ID
				s.printf("           → created (id: %s)\n", created_.ID)
				created++
			} else {
				// In dry-run we use a placeholder so downstream PI dry-run still shows intent.
				appIDMap[src.ID] = "<new-target-id>"
				created++
			}
		} else {
			// Application already exists — check whether updates are needed.
			appIDMap[src.ID] = tgt.ID
			actions := BuildApplicationUpdateActions(&src, tgt)
			if len(actions) == 0 {
				s.printf("  [SKIP]   application %q — already up to date\n", src.Key)
				skipped++
				continue
			}

			s.printf("  [UPDATE] application %q (target id: %s, version: %d)\n", src.Key, tgt.ID, tgt.Version)
			for _, a := range actions {
				s.printf("           • action: %s\n", a["action"])
			}
			if full {
				_, uerr := updateApplication(ctx, s.target, tgt.ID, tgt.Version, actions)
				if uerr != nil {
					errs = append(errs, fmt.Errorf("application %q: %w", src.Key, uerr))
					skipped++
					continue
				}
				updated++
			} else {
				updated++
			}
		}
	}

	s.printf("\nApplications: %d to create, %d to update, %d skipped/errors\n\n",
		created, updated, skipped)

	if len(errs) > 0 {
		return appIDMap, fmt.Errorf("application errors:\n%w", errors.Join(errs...))
	}
	return appIDMap, nil
}

// syncPaymentIntegrations fetches source payment integrations, translates IDs, and
// creates/updates them in the target project.
func (s *Syncer) syncPaymentIntegrations(ctx context.Context, force bool, appIDMap map[string]string) error {
	s.printf("--- Payment Integrations ---\n")

	srcPIs, err := listAllPaymentIntegrations(ctx, s.source)
	if err != nil {
		return fmt.Errorf("fetching source payment integrations: %w", err)
	}
	s.printf("Found %d payment integration(s) in source project %q\n\n", len(srcPIs), s.cfg.Source.ProjectKey)

	// Pre-fetch all target PIs and index by key and name.
	// Indexing by name enables key-change detection: when a source key no longer
	// exists in target we fall back to a name match and issue setKey instead of
	// creating a duplicate.
	allTgtPIs, err := listAllPaymentIntegrations(ctx, s.target)
	if err != nil {
		return fmt.Errorf("fetching target payment integrations: %w", err)
	}
	tgtByKey, tgtByName := IndexPaymentIntegrations(allTgtPIs)

	var errs []error
	created, updated, skipped := 0, 0, 0

	for _, src := range srcPIs {
		src := src // capture loop variable (Go < 1.22)

		// Determine the key to use for matching in target.
		key := src.Key
		if key == "" {
			key = DeriveKey(src.ID, src.Name)
			s.printf("  WARN: payment integration %q has no key; derived key %q\n", src.ID, key)
		}

		// Translate application ID: source app ID → target app ID.
		targetAppID, ok := appIDMap[src.Application.ID]
		if !ok {
			targetAppID = s.resolveTargetAppID(ctx, src.Application.ID, appIDMap)
			if targetAppID == "" {
				errs = append(errs, fmt.Errorf("payment integration %q: cannot resolve target app ID for source app %q", key, src.Application.ID))
				skipped++
				continue
			}
		}

		// Require an explicit deployment mapping for any PI that references a
		// connector deployment. The source deployment ID is cluster-specific and will
		// not resolve in the target — skipping without a mapping would create a broken
		// integration.
		if src.ConnectorDeployment != nil {
			if _, ok := s.cfg.DeploymentMapping[src.ConnectorDeployment.ID]; !ok {
				errs = append(errs, fmt.Errorf(
					"payment integration %q: connectorDeployment %q has no entry in deployment_mapping — "+
						"add it under deployment_mapping in config.yml and retry",
					key, src.ConnectorDeployment.ID))
				skipped++
				continue
			}
		}

		// Match against target: exact key first, name fallback for key-change detection.
		tgt, keyChanged := MatchTargetPI(key, src.Name, tgtByKey, tgtByName)

		if tgt == nil {
			// No match by key or name — truly new, create it.
			draft := PaymentIntegrationDraftFrom(src, targetAppID, s.cfg.DeploymentMapping)
			s.printf("  [CREATE] payment integration %q\n", key)
			if force {
				created_, cerr := createPaymentIntegration(ctx, s.target, draft)
				if cerr != nil {
					errs = append(errs, fmt.Errorf("payment integration %q: %w", key, cerr))
					skipped++
					continue
				}
				s.printf("           → created (id: %s)\n", created_.ID)
				created++
			} else {
				created++
			}
		} else {
			// Matched an existing target PI — compute update actions.
			var actions []UpdateAction
			if keyChanged {
				s.printf("  WARN: matched %q by name (target key %q → %q); will rename\n",
					src.Name, tgt.Key, key)
				actions = append(actions, UpdateAction{"action": "setKey", "key": key})
			}
			actions = append(actions, BuildPaymentIntegrationUpdateActions(src, *tgt, s.cfg.DeploymentMapping)...)

			if len(actions) == 0 {
				s.printf("  [SKIP]   payment integration %q — already up to date\n", key)
				skipped++
				continue
			}

			s.printf("  [UPDATE] payment integration %q (target id: %s, version: %d)\n", key, tgt.ID, tgt.Version)
			for _, a := range actions {
				s.printf("           • action: %s\n", a["action"])
			}
			if force {
				_, uerr := updatePaymentIntegration(ctx, s.target, tgt.ID, tgt.Version, actions)
				if uerr != nil {
					errs = append(errs, fmt.Errorf("payment integration %q: %w", key, uerr))
					skipped++
					continue
				}
				updated++
			} else {
				updated++
			}
		}
	}

	s.printf("\nPayment integrations: %d to create, %d to update, %d skipped/errors\n\n",
		created, updated, skipped)

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("payment integration errors:\n%w", err)
	}
	return nil
}

// IndexPaymentIntegrations builds key and name lookup maps from a slice of PIs.
// Names that appear more than once are excluded from the name index to prevent
// ambiguous matching when falling back from key to name.
func IndexPaymentIntegrations(pis []PaymentIntegration) (byKey, byName map[string]*PaymentIntegration) {
	byKey = make(map[string]*PaymentIntegration, len(pis))
	byName = make(map[string]*PaymentIntegration, len(pis))
	nameSeen := make(map[string]bool, len(pis))

	for i := range pis {
		pi := &pis[i]
		if pi.Key != "" {
			byKey[pi.Key] = pi
		}
		if pi.Name != "" {
			if nameSeen[pi.Name] {
				delete(byName, pi.Name) // ambiguous — remove so we never match the wrong PI
			} else {
				nameSeen[pi.Name] = true
				byName[pi.Name] = pi
			}
		}
	}
	return
}

// MatchTargetPI returns the target PI that corresponds to a source PI, plus
// whether the match was via name (meaning the key changed in source).
// Key match takes priority; name match is the fallback for key-change detection.
func MatchTargetPI(srcKey, srcName string, byKey, byName map[string]*PaymentIntegration) (*PaymentIntegration, bool) {
	if pi := byKey[srcKey]; pi != nil {
		return pi, false
	}
	if srcName != "" {
		if pi := byName[srcName]; pi != nil {
			return pi, true // matched by name — key must have changed in source
		}
	}
	return nil, false
}

// resolveTargetAppID tries to find the target application ID for a given source
// application ID by looking up the source application's key in the target project.
// Returns empty string if resolution fails.
func (s *Syncer) resolveTargetAppID(ctx context.Context, sourceAppID string, appIDMap map[string]string) string {
	// Already mapped?
	if id, ok := appIDMap[sourceAppID]; ok {
		return id
	}
	// Try to fetch the source application to get its key, then look it up in target.
	var srcApp Application
	if err := s.source.Get(ctx, "/applications/"+sourceAppID, &srcApp); err != nil {
		return ""
	}
	tgt, err := getApplicationByKey(ctx, s.target, srcApp.Key)
	if err != nil || tgt == nil {
		return ""
	}
	// Cache for future lookups.
	appIDMap[sourceAppID] = tgt.ID
	return tgt.ID
}

func (s *Syncer) printf(format string, args ...interface{}) {
	fmt.Fprintf(s.out, format, args...)
}

// isNotFound returns true when err wraps an HTTP 404 response.
func isNotFound(err error) bool {
	var e *client.HTTPError
	return errors.As(err, &e) && e.StatusCode == http.StatusNotFound
}
