package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/schollz/progressbar/v3"

	"github.com/commercetools/checkout-data-sync/internal/client"
	"github.com/commercetools/checkout-data-sync/internal/config"
)

// defaultConcurrency is the number of resources processed in parallel within
// a single phase (applications, then payment integrations). Chosen to match
// the tuned MaxConnsPerHost in the HTTP client; raising it further adds no
// throughput because the transport caps parallel connections.
const defaultConcurrency = 16

type Syncer struct {
	source      *client.Client
	target      *client.Client
	cfg         *config.Config
	out         io.Writer
	concurrency int
	logMu       sync.Mutex // serialises writes to out so parallel log lines don't interleave mid-line

	// progressOut is where progress bars are rendered. Nil means no bar
	// (non-TTY, tests, or dry-run). Separate from out so bar ANSI codes
	// don't corrupt log output on the main stream.
	progressOut io.Writer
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

// SetProgressOutput enables progress-bar rendering to the given writer.
// Typical callers pass os.Stderr when it's an interactive TTY, and leave it
// unset otherwise. When unset, no progress bar is drawn (per-line logs still
// go to out as usual).
func (s *Syncer) SetProgressOutput(w io.Writer) {
	s.progressOut = w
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

	// Emit HTTP metrics summary for both clients so users can see throughput,
	// tail latency, and error counts without re-running under a profiler.
	s.writeMetricsSummary()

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

	// Pipeline stage 1 (fetch): source and target lists are independent, so
	// run them concurrently and wait for both. Cuts the list wall-time from
	// t_src + t_tgt to max(t_src, t_tgt).
	var (
		srcApps, tgtApps []Application
		srcErr, tgtErr   error
		wg               sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcApps, srcErr = listAllApplications(ctx, s.source)
	}()
	go func() {
		defer wg.Done()
		tgtApps, tgtErr = listAllApplications(ctx, s.target)
	}()
	wg.Wait()

	if srcErr != nil {
		return nil, fmt.Errorf("fetching source applications: %w", srcErr)
	}
	if tgtErr != nil {
		return nil, fmt.Errorf("fetching target applications: %w", tgtErr)
	}
	if len(s.cfg.Applications) > 0 {
		allowlist := make(map[string]struct{}, len(s.cfg.Applications))
		for _, key := range s.cfg.Applications {
			allowlist[key] = struct{}{}
		}
		filtered := srcApps[:0]
		for _, app := range srcApps {
			if _, ok := allowlist[app.Key]; ok {
				filtered = append(filtered, app)
			}
		}
		srcApps = filtered
		s.printf("Processing %d of %d application(s) from source project %q (filtered by config: %v)\n\n",
			len(srcApps), len(allowlist), s.cfg.Source.ProjectKey, s.cfg.Applications)
	} else {
		s.printf("Processing %d application(s) from source project %q\n\n", len(srcApps), s.cfg.Source.ProjectKey)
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

	var bar progressBar = noopBar{}
	if full {
		bar = s.newPhaseBar(len(srcApps), "applications")
	}

	run := func(src Application) {
		defer func() { _ = bar.Add(1) }()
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

	runInPool(s.concurrency, srcApps, run)
	_ = bar.Finish()

	s.printf("\nApplications: %d to create, %d to update, %d skipped/errors\n\n",
		created, updated, skipped)

	if len(errs) > 0 {
		return appIDMap, fmt.Errorf("application errors:\n%w", errors.Join(errs...))
	}
	return appIDMap, nil
}

// runInPool runs fn for each item with at most concurrency workers active at
// once. Returns after every item has been processed.
func runInPool[T any](concurrency int, items []T, fn func(T)) {
	if concurrency < 1 {
		concurrency = 1
	}
	ch := make(chan T)
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range ch {
				fn(item)
			}
		}()
	}
	for i := range items {
		ch <- items[i]
	}
	close(ch)
	wg.Wait()
}

// buildDeploymentMapping merges the config-supplied deployment_mapping with
// auto-resolved entries derived by matching connector repository URL+tag across
// the source and target Connect APIs.
//
// Config entries always win (explicit overrides auto-resolved). Only deployment
// IDs referenced by source payment integrations are resolved, to avoid
// unnecessary API calls.
func (s *Syncer) buildDeploymentMapping(ctx context.Context, srcPIs []PaymentIntegration) (map[string]string, error) {
	// Collect unique deployment IDs referenced by source PIs.
	seen := make(map[string]struct{})
	var ids []string
	for _, pi := range srcPIs {
		if pi.ConnectorDeployment != nil {
			if _, ok := seen[pi.ConnectorDeployment.ID]; !ok {
				seen[pi.ConnectorDeployment.ID] = struct{}{}
				ids = append(ids, pi.ConnectorDeployment.ID)
			}
		}
	}

	if len(ids) == 0 {
		return s.cfg.DeploymentMapping, nil
	}

	srcConnectURL := s.cfg.Source.EffectiveConnectAPIURL() + "/" + s.cfg.Source.ProjectKey + "/deployments"
	tgtConnectURL := s.cfg.Target.EffectiveConnectAPIURL() + "/" + s.cfg.Target.ProjectKey + "/deployments"

	// Determine how many of the referenced deployments are not covered by config.
	uncovered := 0
	for _, id := range ids {
		if _, ok := s.cfg.DeploymentMapping[id]; !ok {
			uncovered++
		}
	}
	if uncovered > 0 {
		s.printf("  No deployment mapping found in config for %d deployment(s) — switching to auto-detect mode via Connect API\n", uncovered)
	}

	mapping, autoResolved, err := resolveDeploymentMapping(
		ctx,
		s.source,
		s.target,
		srcConnectURL,
		tgtConnectURL,
		ids,
		s.cfg.DeploymentMapping,
	)
	if err != nil {
		return nil, err
	}

	for _, r := range autoResolved {
		s.printf("  matched deployment %q → %q (repo: %s @ %s)\n", r.SourceID, r.TargetID, r.RepoURL, r.RepoTag)
	}

	return mapping, nil
}

// syncPaymentIntegrations fetches source payment integrations, translates IDs, and
// creates/updates them in the target project using a bounded worker pool.
func (s *Syncer) syncPaymentIntegrations(ctx context.Context, force bool, appIDMap map[string]string) error {
	s.printf("--- Payment Integrations ---\n")

	// Pipeline stage 1 (fetch): source and target PI lists are independent.
	// Run them concurrently — same shape as the applications phase.
	var (
		srcPIs, allTgtPIs []PaymentIntegration
		srcErr, tgtErr    error
		wg                sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		srcPIs, srcErr = listAllPaymentIntegrations(ctx, s.source)
	}()
	go func() {
		defer wg.Done()
		// Name index enables key-change detection: when a source key no longer
		// exists in target we fall back to a name match and issue setKey
		// instead of creating a duplicate.
		allTgtPIs, tgtErr = listAllPaymentIntegrations(ctx, s.target)
	}()
	wg.Wait()

	if srcErr != nil {
		return fmt.Errorf("fetching source payment integrations: %w", srcErr)
	}
	if tgtErr != nil {
		return fmt.Errorf("fetching target payment integrations: %w", tgtErr)
	}
	if len(s.cfg.Applications) > 0 {
		filtered := srcPIs[:0]
		for _, pi := range srcPIs {
			if _, ok := appIDMap[pi.Application.ID]; ok {
				filtered = append(filtered, pi)
			}
		}
		srcPIs = filtered
		s.printf("Processing %d payment integration(s) from source project %q (belonging to selected applications)\n\n",
			len(srcPIs), s.cfg.Source.ProjectKey)
	} else {
		s.printf("Processing %d payment integration(s) from source project %q\n\n", len(srcPIs), s.cfg.Source.ProjectKey)
	}

	deploymentMapping, err := s.buildDeploymentMapping(ctx, srcPIs)
	if err != nil {
		return fmt.Errorf("resolving deployment mapping: %w", err)
	}
	s.printf("\n")

	tgtByKey, tgtByName := IndexPaymentIntegrations(allTgtPIs)

	var errsMu sync.Mutex
	var errs []error

	var created, updated, skipped int64

	var bar progressBar = noopBar{}
	if force {
		bar = s.newPhaseBar(len(srcPIs), "payment-integrations")
	}

	run := func(src PaymentIntegration) {
		defer func() { _ = bar.Add(1) }()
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

		// Match against target: exact key first, name fallback for key-change detection.
		tgt, keyChanged := MatchTargetPI(key, src.Name, tgtByKey, tgtByName)

		if tgt == nil {
			draft := PaymentIntegrationDraftFrom(src, targetAppID, deploymentMapping)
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
		actions = append(actions, BuildPaymentIntegrationUpdateActions(src, *tgt, deploymentMapping)...)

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

	runInPool(s.concurrency, srcPIs, run)
	_ = bar.Finish()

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

// writeMetricsSummary renders per-client HTTP metrics (RPS, status codes,
// latency percentiles) at the end of Sync so operators can see throughput and
// error shape without re-running under a profiler.
func (s *Syncer) writeMetricsSummary() {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	s.source.Metrics().Snapshot().Write(s.out, "source")
	s.target.Metrics().Snapshot().Write(s.out, "target")
}

// progressBar is the minimal interface syncer needs from progressbar.ProgressBar;
// this lets us swap in a no-op implementation when progress rendering is disabled.
type progressBar interface {
	Add(int) error
	Finish() error
}

// noopBar is used when progress rendering is disabled (non-TTY, tests, dry-run).
type noopBar struct{}

func (noopBar) Add(int) error { return nil }
func (noopBar) Finish() error { return nil }

// newPhaseBar returns a progress bar for an execution phase, or a no-op bar
// when s.progressOut is nil. The bar is written to s.progressOut (typically
// os.Stderr) so its ANSI control codes don't corrupt the main log stream.
func (s *Syncer) newPhaseBar(total int, description string) progressBar {
	if s.progressOut == nil || total <= 0 {
		return noopBar{}
	}
	return progressbar.NewOptions(total,
		progressbar.OptionSetWriter(s.progressOut),
		progressbar.OptionSetDescription(description),
		progressbar.OptionShowCount(),
		progressbar.OptionShowIts(),
		progressbar.OptionSetItsString("res"),
		progressbar.OptionThrottle(100*time.Millisecond),
		progressbar.OptionClearOnFinish(),
		progressbar.OptionSetRenderBlankState(true),
	)
}
