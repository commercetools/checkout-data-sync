package sync

import (
	"context"
	"fmt"
	"reflect"

	"github.com/commercetools/checkout-data-sync/internal/client"
)

const appPageSize = 500

// IndexApplications builds a key→application lookup map. Applications with an
// empty key (shouldn't happen in practice, keys are required) are skipped.
func IndexApplications(apps []Application) map[string]*Application {
	byKey := make(map[string]*Application, len(apps))
	for i := range apps {
		a := &apps[i]
		if a.Key != "" {
			byKey[a.Key] = a
		}
	}
	return byKey
}

// listAllApplications fetches every application from a project, paging as needed.
func listAllApplications(ctx context.Context, c *client.Client) ([]Application, error) {
	var all []Application
	for offset := 0; ; {
		var page ApplicationsPage
		path := fmt.Sprintf("/applications?limit=%d&offset=%d", appPageSize, offset)
		if err := c.Get(ctx, path, &page); err != nil {
			return nil, fmt.Errorf("listing applications (offset %d): %w", offset, err)
		}
		if all == nil {
			all = make([]Application, 0, page.Total) // pre-allocate on first page
		}
		all = append(all, page.Results...)
		offset += page.Count
		if offset >= page.Total {
			break
		}
	}
	return all, nil
}

// getApplicationByKey fetches a single application by key, returning nil if not found.
func getApplicationByKey(ctx context.Context, c *client.Client, key string) (*Application, error) {
	var app Application
	if err := c.Get(ctx, "/applications/key="+key, &app); err != nil {
		// commercetools returns 404 when the resource doesn't exist.
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &app, nil
}

// createApplication creates a new application and returns the created resource.
func createApplication(ctx context.Context, c *client.Client, draft ApplicationDraft) (*Application, error) {
	var app Application
	if err := c.Post(ctx, "/applications", draft, &app); err != nil {
		return nil, fmt.Errorf("creating application %q: %w", draft.Key, err)
	}
	return &app, nil
}

// updateApplication applies a set of update actions to an existing application.
func updateApplication(ctx context.Context, c *client.Client, id string, version int, actions []UpdateAction) (*Application, error) {
	req := UpdateRequest{Version: version, Actions: actions}
	var app Application
	if err := c.Post(ctx, "/applications/"+id, req, &app); err != nil {
		return nil, fmt.Errorf("updating application %q: %w", id, err)
	}
	return &app, nil
}

// ApplicationDraftFrom converts a source Application into a creation draft,
// stripping all server-generated fields (id, version, timestamps, agreement IDs).
func ApplicationDraftFrom(src Application) ApplicationDraft {
	draft := ApplicationDraft{
		Key:                    src.Key,
		Name:                   src.Name,
		Mode:                   src.Mode,
		Status:                 src.Status,
		Description:            src.Description,
		Logo:                   src.Logo,
		Countries:              src.Countries,
		AllowedOrigins:         src.AllowedOrigins,
		PaymentsConfiguration:  src.PaymentsConfiguration,
		DiscountsConfiguration: src.DiscountsConfiguration,
	}
	for _, a := range src.Agreements {
		draft.Agreements = append(draft.Agreements, ApplicationAgreementDraft{
			Name:   a.Name,
			Type:   a.Type,
			Status: a.Status,
			Text:   a.Text,
		})
	}
	return draft
}

// BuildApplicationUpdateActions returns the minimal set of update actions needed
// to make target match source. Key and mode are immutable and are not included.
//
// Fast path: if src and tgt fingerprint identically, no fields differ — return
// nil up front and skip the 8 field-level reflect.DeepEqual calls below.
func BuildApplicationUpdateActions(src, tgt *Application) []UpdateAction {
	if ApplicationFingerprint(*src) == ApplicationFingerprint(*tgt) {
		return nil
	}

	var actions []UpdateAction

	if src.Name != tgt.Name {
		actions = append(actions, UpdateAction{"action": "setName", "name": src.Name})
	}
	if src.Status != tgt.Status {
		actions = append(actions, UpdateAction{"action": "setStatus", "status": src.Status})
	}
	if !reflect.DeepEqual(src.Description, tgt.Description) {
		actions = append(actions, UpdateAction{"action": "setDescription", "description": src.Description})
	}
	if !reflect.DeepEqual(src.Logo, tgt.Logo) {
		actions = append(actions, UpdateAction{"action": "setApplicationLogo", "logo": src.Logo})
	}
	if !reflect.DeepEqual(src.Countries, tgt.Countries) {
		actions = append(actions, UpdateAction{"action": "setCountries", "countries": src.Countries})
	}
	if !reflect.DeepEqual(src.AllowedOrigins, tgt.AllowedOrigins) {
		actions = append(actions, UpdateAction{"action": "setAllowedOrigins", "allowedOrigins": src.AllowedOrigins})
	}
	if !reflect.DeepEqual(src.PaymentsConfiguration, tgt.PaymentsConfiguration) {
		actions = append(actions, UpdateAction{"action": "setPaymentsConfiguration", "paymentsConfiguration": src.PaymentsConfiguration})
	}
	if !reflect.DeepEqual(src.DiscountsConfiguration, tgt.DiscountsConfiguration) {
		actions = append(actions, UpdateAction{"action": "setDiscountsConfiguration", "discountsConfiguration": src.DiscountsConfiguration})
	}

	// Sync agreements: match source and target by name, add/remove/update as needed.
	actions = append(actions, buildAgreementActions(src.Agreements, tgt.Agreements)...)

	return actions
}

// buildAgreementActions diffs source vs target agreements (matched by name).
func buildAgreementActions(srcAgreements []ApplicationAgreement, tgtAgreements []ApplicationAgreement) []UpdateAction {
	var actions []UpdateAction

	// Index target agreements by name for fast lookup.
	tgtByName := make(map[string]ApplicationAgreement, len(tgtAgreements))
	for _, a := range tgtAgreements {
		tgtByName[a.Name] = a
	}

	// Index source agreements by name for removal detection.
	srcByName := make(map[string]struct{}, len(srcAgreements))
	for _, a := range srcAgreements {
		srcByName[a.Name] = struct{}{}
	}

	// Add or update agreements present in source.
	for _, src := range srcAgreements {
		tgt, exists := tgtByName[src.Name]
		if !exists {
			// Agreement missing in target — add it.
			actions = append(actions, UpdateAction{
				"action": "addAgreement",
				"agreement": ApplicationAgreementDraft{
					Name:   src.Name,
					Type:   src.Type,
					Status: src.Status,
					Text:   src.Text,
				},
			})
		} else {
			// Agreement exists — emit one action per changed field.
			if src.Name != tgt.Name {
				actions = append(actions, UpdateAction{
					"action":      "setAgreementName",
					"agreementId": tgt.ID,
					"name":        src.Name,
				})
			}
			if src.Type != tgt.Type {
				actions = append(actions, UpdateAction{
					"action":      "setAgreementType",
					"agreementId": tgt.ID,
					"type":        src.Type,
				})
			}
			if src.Status != tgt.Status {
				actions = append(actions, UpdateAction{
					"action":      "setAgreementStatus",
					"agreementId": tgt.ID,
					"status":      src.Status,
				})
			}
			if !reflect.DeepEqual(src.Text, tgt.Text) {
				actions = append(actions, UpdateAction{
					"action":      "setAgreementText",
					"agreementId": tgt.ID,
					"text":        src.Text,
				})
			}
		}
	}

	// Remove agreements present in target but absent in source.
	for _, tgt := range tgtAgreements {
		if _, ok := srcByName[tgt.Name]; !ok {
			actions = append(actions, UpdateAction{
				"action":      "removeAgreement",
				"agreementId": tgt.ID,
			})
		}
	}

	return actions
}
