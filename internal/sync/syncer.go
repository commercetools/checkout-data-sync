package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/commercetools/checkout-data-sync/internal/client"
	"github.com/commercetools/checkout-data-sync/internal/config"
)

// defaultConcurrency is the number of resources processed in parallel within
// a single phase (applications, then payment integrations). Chosen to match
// the tuned MaxConnsPerHost in the HTTP client; raising it further adds no
// throughput because the transport caps parallel connections.
const defaultConcurrency = 16

type apiClient interface {
	Get(ctx context.Context, path string, result interface{}) error
	Post(ctx context.Context, path string, body interface{}, result interface{}) error
	Delete(ctx context.Context, path string) error
}

type Syncer struct {
	source      apiClient
	target      apiClient
	cfg         *config.Config
	out         io.Writer
	concurrency int
	logMu       sync.Mutex // serialises writes to out so parallel log lines don't interleave mid-line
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
	return &Syncer{
		source:      src,
		target:      tgt,
		cfg:         cfg,
		out:         out,
		concurrency: defaultConcurrency,
	}, nil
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

// syncApplications fetches source apps, compares against a single pre-fetched
// list of target apps, and creates/updates in parallel within a bounded worker
// pool. Returns a map of sourceAppID → targetAppID for downstream use.
func (s *Syncer) syncApplications(ctx context.Context, full bool) (map[string]string, error) {
	s.printf("--- Applications ---\n")

	srcApps, err := listAllApplications(ctx, s.source)
	if err != nil {
		return nil, fmt.Errorf("fetching source applications: %w", err)
	}
	s.printf("Found %d application(s) in source project %q\n\n", len(srcApps), s.cfg.Source.ProjectKey)

	// Batch lookup: fetch all target apps once, index by key. Replaces N
	// per-source GET /applications/key={key} round-trips with a single paged
	// list call.
	tgtApps, err := listAllApplications(ctx, s.target)
	if err != nil {
		return nil, fmt.Errorf("fetching target applications: %w", err)
	}
	tgtByKey := IndexApplications(tgtApps)

	appIDMap := make(map[string]string, len(srcApps))
	var mapMu sync.Mutex

	var errsMu sync.Mutex
	var errs []error

	var created, updated, skipped int64

	// Pre-populate the ID map for every source app that already exists in target.
	// Doing this up front — rather than inside each worker — means the map is
	// complete before the PI phase starts, regardless of worker ordering, and
	// also ensures dry-run produces a useful appIDMap.
	for i := range srcApps {
		src := &srcApps[i]
		if t := tgtByKey[src.Key]; t != nil {
			appIDMap[src.ID] = t.ID
		}
	}

	run := func(src Application) {
		tgt := tgtByKey[src.Key]

		if tgt == nil {
			s.printf("  [CREATE] application %q\n", src.Key)
			if full {
				createdApp, cerr := createApplication(ctx, s.target, ApplicationDraftFrom(src))
				if cerr != nil {
					errsMu.Lock()
					errs = append(errs, fmt.Errorf("application %q: %w", src.Key, cerr))
					errsMu.Unlock()
					atomic.AddInt64(&skipped, 1)
					return
				}
				mapMu.Lock()
				appIDMap[src.ID] = createdApp.ID
				mapMu.Unlock()
				s.printf("           → created (id: %s)\n", createdApp.ID)
				atomic.AddInt64(&created, 1)
			} else {
				// In dry-run we still need a placeholder so downstream PI dry-run shows intent.
				mapMu.Lock()
				appIDMap[src.ID] = "<new-target-id>"
				mapMu.Unlock()
				atomic.AddInt64(&created, 1)
			}
			return
		}

		actions := BuildApplicationUpdateActions(&src, tgt)
		if len(actions) == 0 {
			s.printf("  [SKIP]   application %q — already up to date\n", src.Key)
			atomic.AddInt64(&skipped, 1)
			return
		}

		s.printf("  [UPDATE] application %q (target id: %s, version: %d)\n", src.Key, tgt.ID, tgt.Version)
		for _, a := range actions {
			s.printf("           • action: %s\n", a["action"])
		}
		if full {
			if _, uerr := updateApplication(ctx, s.target, tgt.ID, tgt.Version, actions); uerr != nil {
				errsMu.Lock()
				errs = append(errs, fmt.Errorf("application %q: %w", src.Key, uerr))
				errsMu.Unlock()
				atomic.AddInt64(&skipped, 1)
				return
			}
		}
		atomic.AddInt64(&updated, 1)
	}

	s.runInPool(srcApps, func(src Application) { run(src) })

	s.printf("\nApplications: %d to create, %d to update, %d skipped/errors\n\n",
		created, updated, skipped)

	if len(errs) > 0 {
		return appIDMap, fmt.Errorf("application errors:\n%w", errors.Join(errs...))
	}
	return appIDMap, nil
}

// runInPool runs fn for every element of items using up to s.concurrency
// worker goroutines, blocking until all workers complete.
func runInPool[T any](concurrency int, items []T, fn func(T)) {
	if concurrency < 1 {
		concurrency = 1
	}
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i := range items {
		item := items[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			fn(item)
		}()
	}
	wg.Wait()
}

func (s *Syncer) runInPool(apps []Application, fn func(Application)) {
	runInPool(s.concurrency, apps, fn)
}

func (s *Syncer) runPIsInPool(pis []PaymentIntegration, fn func(PaymentIntegration)) {
	runInPool(s.concurrency, pis, fn)
}

// syncPaymentIntegrations fetches source payment integrations, translates IDs, and
// creates/updates them in the target project using a bounded worker pool.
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

	var errsMu sync.Mutex
	var errs []error

	var created, updated, skipped int64

	run := func(src PaymentIntegration) {
		// Determine the key to use for matching in target.
		key := src.Key
		if key == "" {
			key = DeriveKey(src.ID, src.Name)
			s.printf("  WARN: payment integration %q has no key; derived key %q\n", src.ID, key)
		}

		// Translate application ID: source app ID → target app ID. appIDMap is
		// populated during syncApplications and is only read here — no locking
		// needed because the apps phase has already returned.
		targetAppID, ok := appIDMap[src.Application.ID]
		if !ok {
			targetAppID = s.resolveTargetAppID(ctx, src.Application.ID, appIDMap)
			if targetAppID == "" {
				errsMu.Lock()
				errs = append(errs, fmt.Errorf("payment integration %q: cannot resolve target app ID for source app %q", key, src.Application.ID))
				errsMu.Unlock()
				atomic.AddInt64(&skipped, 1)
				return
			}
		}

		// Require an explicit deployment mapping for any PI that references a
		// connector deployment. The source deployment ID is cluster-specific and
		// will not resolve in the target — skipping without a mapping would
		// create a broken integration.
		if src.ConnectorDeployment != nil {
			if _, ok := s.cfg.DeploymentMapping[src.ConnectorDeployment.ID]; !ok {
				errsMu.Lock()
				errs = append(errs, fmt.Errorf(
					"payment integration %q: connectorDeployment %q has no entry in deployment_mapping — "+
						"add it under deployment_mapping in config.yml and retry",
					key, src.ConnectorDeployment.ID))
				errsMu.Unlock()
				atomic.AddInt64(&skipped, 1)
				return
			}
		}

		// Match against target: exact key first, name fallback for key-change detection.
		tgt, keyChanged := MatchTargetPI(key, src.Name, tgtByKey, tgtByName)

		if tgt == nil {
			draft := PaymentIntegrationDraftFrom(src, targetAppID, s.cfg.DeploymentMapping)
			s.printf("  [CREATE] payment integration %q\n", key)
			if force {
				createdPI, cerr := createPaymentIntegration(ctx, s.target, draft)
				if cerr != nil {
					errsMu.Lock()
					errs = append(errs, fmt.Errorf("payment integration %q: %w", key, cerr))
					errsMu.Unlock()
					atomic.AddInt64(&skipped, 1)
					return
				}
				s.printf("           → created (id: %s)\n", createdPI.ID)
			}
			atomic.AddInt64(&created, 1)
			return
		}

		var actions []UpdateAction
		if keyChanged {
			s.printf("  WARN: matched %q by name (target key %q → %q); will rename\n",
				src.Name, tgt.Key, key)
			actions = append(actions, UpdateAction{"action": "setKey", "key": key})
		}
		actions = append(actions, BuildPaymentIntegrationUpdateActions(src, *tgt, s.cfg.DeploymentMapping)...)

		if len(actions) == 0 {
			s.printf("  [SKIP]   payment integration %q — already up to date\n", key)
			atomic.AddInt64(&skipped, 1)
			return
		}

		s.printf("  [UPDATE] payment integration %q (target id: %s, version: %d)\n", key, tgt.ID, tgt.Version)
		for _, a := range actions {
			s.printf("           • action: %s\n", a["action"])
		}
		if force {
			if _, uerr := updatePaymentIntegration(ctx, s.target, tgt.ID, tgt.Version, actions); uerr != nil {
				errsMu.Lock()
				errs = append(errs, fmt.Errorf("payment integration %q: %w", key, uerr))
				errsMu.Unlock()
				atomic.AddInt64(&skipped, 1)
				return
			}
		}
		atomic.AddInt64(&updated, 1)
	}

	s.runPIsInPool(srcPIs, func(src PaymentIntegration) { run(src) })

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
// Returns empty string if resolution fails. Read-only with respect to appIDMap
// so it can be called safely from parallel PI workers; the per-PI API cost is
// tolerable because this path only fires for out-of-scope source apps.
func (s *Syncer) resolveTargetAppID(ctx context.Context, sourceAppID string, appIDMap map[string]string) string {
	if id, ok := appIDMap[sourceAppID]; ok {
		return id
	}
	var srcApp Application
	if err := s.source.Get(ctx, "/applications/"+sourceAppID, &srcApp); err != nil {
		return ""
	}
	tgt, err := getApplicationByKey(ctx, s.target, srcApp.Key)
	if err != nil || tgt == nil {
		return ""
	}
	return tgt.ID
}

// printf writes a single formatted line to s.out. It is safe to call from
// multiple goroutines: the mutex ensures each line is emitted atomically so
// parallel workers don't interleave mid-line.
func (s *Syncer) printf(format string, args ...interface{}) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	fmt.Fprintf(s.out, format, args...)
}

// isNotFound returns true when err wraps an HTTP 404 response.
func isNotFound(err error) bool {
	var e *client.HTTPError
	return errors.As(err, &e) && e.StatusCode == http.StatusNotFound
}
