package sync

import (
	"context"
	"fmt"
	"strings"

	"github.com/commercetools/checkout-data-sync/internal/client"
)

// listAllDeployments fetches every deployment from the Connect API using the
// given client (authenticated against the project) and connectAPIURL as the
// base host (e.g. https://connect.eu-central-1.aws.escemo.com).
func listAllDeployments(ctx context.Context, c *client.Client, connectAPIURL string) ([]Deployment, error) {
	var results []Deployment
	limit := 500
	offset := 0

	for {
		var page DeploymentsPage
		path := fmt.Sprintf("%s?limit=%d&offset=%d", connectAPIURL, limit, offset)
		if err := c.GetURL(ctx, path, &page); err != nil {
			return nil, err
		}
		results = append(results, page.Results...)
		if len(results) >= page.Total {
			break
		}
		offset += limit
	}
	return results, nil
}

// repoKey returns the canonical match key for a deployment: "url@tag".
// Both fields are lower-cased and trimmed to avoid case/whitespace mismatches.
func repoKey(url, tag string) string {
	return strings.ToLower(strings.TrimSpace(url)) + "@" + strings.ToLower(strings.TrimSpace(tag))
}

// ResolvedDeployment holds the result of a single auto-resolved deployment match.
type ResolvedDeployment struct {
	SourceID string
	TargetID string
	RepoURL  string
	RepoTag  string
}

// resolveDeploymentMapping builds a source-deployment-ID → target-deployment-ID
// map by matching on connector repository URL + tag.
//
// Only IDs in needsResolution that are absent from configMapping are looked up.
// Returns the merged mapping and the list of auto-resolved entries (for logging).
func resolveDeploymentMapping(
	ctx context.Context,
	srcClient *client.Client,
	tgtClient *client.Client,
	srcConnectURL string,
	tgtConnectURL string,
	needsResolution []string,
	configMapping map[string]string,
) (map[string]string, []ResolvedDeployment, error) {
	// Start with config so explicit entries always win.
	resolved := make(map[string]string, len(configMapping))
	for k, v := range configMapping {
		resolved[k] = v
	}

	// Only auto-resolve IDs not already covered by config.
	var toResolve []string
	for _, id := range needsResolution {
		if _, ok := resolved[id]; !ok {
			toResolve = append(toResolve, id)
		}
	}
	if len(toResolve) == 0 {
		return resolved, nil, nil
	}

	// Fetch full details for each source deployment to get its repo URL+tag.
	type srcInfo struct {
		repoKey string
		url     string
		tag     string
	}
	srcInfos := make(map[string]srcInfo, len(toResolve))
	for _, id := range toResolve {
		var d Deployment
		if err := srcClient.GetURL(ctx, fmt.Sprintf("%s/%s", srcConnectURL, id), &d); err != nil {
			return nil, nil, fmt.Errorf("fetching source deployment %q: %w", id, err)
		}
		srcInfos[id] = srcInfo{
			repoKey: repoKey(d.Connector.Repository.URL, d.Connector.Repository.Tag),
			url:     d.Connector.Repository.URL,
			tag:     d.Connector.Repository.Tag,
		}
	}

	// Fetch all target deployments and index by repoKey.
	tgtDeployments, err := listAllDeployments(ctx, tgtClient, tgtConnectURL)
	if err != nil {
		return nil, nil, fmt.Errorf("fetching target deployments: %w", err)
	}

	tgtByRepoKey := make(map[string]string) // repoKey → tgt deployment ID
	duplicates := make(map[string]struct{}) // repoKeys with >1 match
	for _, d := range tgtDeployments {
		rk := repoKey(d.Connector.Repository.URL, d.Connector.Repository.Tag)
		if _, exists := tgtByRepoKey[rk]; exists {
			duplicates[rk] = struct{}{}
		} else {
			tgtByRepoKey[rk] = d.ID
		}
	}

	var autoResolved []ResolvedDeployment
	var errs []string
	for srcID, info := range srcInfos {
		if _, dup := duplicates[info.repoKey]; dup {
			errs = append(errs, fmt.Sprintf(
				"  deployment %q: multiple target deployments match %q — add an explicit entry under deployment_mapping to disambiguate",
				srcID, info.repoKey,
			))
			continue
		}
		tgtID, ok := tgtByRepoKey[info.repoKey]
		if !ok {
			errs = append(errs, fmt.Sprintf(
				"  deployment %q: no target deployment found matching %q",
				srcID, info.repoKey,
			))
			continue
		}
		resolved[srcID] = tgtID
		autoResolved = append(autoResolved, ResolvedDeployment{
			SourceID: srcID,
			TargetID: tgtID,
			RepoURL:  info.url,
			RepoTag:  info.tag,
		})
	}

	if len(errs) > 0 {
		return nil, nil, fmt.Errorf("could not resolve deployment mapping:\n%s", strings.Join(errs, "\n"))
	}
	return resolved, autoResolved, nil
}
