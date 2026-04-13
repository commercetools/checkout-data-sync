package sync

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"unicode"
)

const piPageSize = 500

// listAllPaymentIntegrations fetches every payment integration from a project.
func listAllPaymentIntegrations(ctx context.Context, c apiClient) ([]PaymentIntegration, error) {
	var all []PaymentIntegration
	for offset := 0; ; {
		var page PaymentIntegrationsPage
		path := fmt.Sprintf("/payment-integrations?limit=%d&offset=%d", piPageSize, offset)
		if err := c.Get(ctx, path, &page); err != nil {
			return nil, fmt.Errorf("listing payment integrations (offset %d): %w", offset, err)
		}
		if all == nil {
			all = make([]PaymentIntegration, 0, page.Total) // pre-allocate on first page
		}
		all = append(all, page.Results...)
		offset += page.Count
		if offset >= page.Total {
			break
		}
	}
	return all, nil
}

// getPaymentIntegrationByKey fetches a single payment integration by key, returning nil if not found.
func getPaymentIntegrationByKey(ctx context.Context, c apiClient, key string) (*PaymentIntegration, error) {
	var pi PaymentIntegration
	if err := c.Get(ctx, "/payment-integrations/key="+key, &pi); err != nil {
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &pi, nil
}

// createPaymentIntegration creates a new payment integration.
func createPaymentIntegration(ctx context.Context, c apiClient, draft PaymentIntegrationDraft) (*PaymentIntegration, error) {
	var pi PaymentIntegration
	if err := c.Post(ctx, "/payment-integrations", draft, &pi); err != nil {
		return nil, fmt.Errorf("creating payment integration %q: %w", draft.Key, err)
	}
	return &pi, nil
}

// updatePaymentIntegration applies update actions to an existing payment integration.
func updatePaymentIntegration(ctx context.Context, c apiClient, id string, version int, actions []UpdateAction) (*PaymentIntegration, error) {
	req := UpdateRequest{Version: version, Actions: actions}
	var pi PaymentIntegration
	if err := c.Post(ctx, "/payment-integrations/"+id, req, &pi); err != nil {
		return nil, fmt.Errorf("updating payment integration %q: %w", id, err)
	}
	return &pi, nil
}

// PaymentIntegrationDraftFrom builds a creation draft from a source integration,
// translating the application ID and connector deployment ID.
func PaymentIntegrationDraftFrom(
	src PaymentIntegration,
	targetAppID string,
	deploymentMapping map[string]string,
) PaymentIntegrationDraft {
	key := src.Key
	if key == "" {
		key = DeriveKey(src.ID, src.Name)
	}

	draft := PaymentIntegrationDraft{
		Key:                            key,
		Type:                           src.Type,
		Name:                           src.Name,
		Status:                         src.Status,
		ComponentType:                  src.ComponentType,
		Predicate:                      src.Predicate,
		DisplayInfo:                    src.DisplayInfo,
		SortingInfo:                    src.SortingInfo,
		AutomatedReversalConfiguration: src.AutomatedReversalConfiguration,
		Application: Reference{
			ID:     targetAppID,
			TypeID: "application",
		},
	}

	if src.ConnectorDeployment != nil {
		targetDeploymentID := src.ConnectorDeployment.ID
		if mapped, ok := deploymentMapping[src.ConnectorDeployment.ID]; ok {
			targetDeploymentID = mapped
		}
		draft.ConnectorDeployment = &Reference{
			ID:     targetDeploymentID,
			TypeID: "deployment",
		}
	}

	return draft
}

// BuildPaymentIntegrationUpdateActions returns the minimal set of update actions
// to make target match source (key, type and application reference are excluded).
func BuildPaymentIntegrationUpdateActions(
	src PaymentIntegration,
	tgt PaymentIntegration,
	deploymentMapping map[string]string,
) []UpdateAction {
	var actions []UpdateAction

	if src.Name != tgt.Name {
		actions = append(actions, UpdateAction{"action": "setName", "name": src.Name})
	}
	if src.Status != tgt.Status {
		actions = append(actions, UpdateAction{"action": "setStatus", "status": src.Status})
	}
	if src.ComponentType != tgt.ComponentType {
		actions = append(actions, UpdateAction{"action": "setComponentType", "componentType": src.ComponentType})
	}
	if src.Predicate != tgt.Predicate {
		actions = append(actions, UpdateAction{"action": "setPredicate", "predicate": src.Predicate})
	}
	if !reflect.DeepEqual(src.DisplayInfo, tgt.DisplayInfo) {
		actions = append(actions, UpdateAction{"action": "setDisplayInfo", "displayInfo": src.DisplayInfo})
	}
	if !reflect.DeepEqual(src.SortingInfo, tgt.SortingInfo) {
		actions = append(actions, UpdateAction{"action": "setSortingInfo", "sortingInfo": src.SortingInfo})
	}
	if !reflect.DeepEqual(src.AutomatedReversalConfiguration, tgt.AutomatedReversalConfiguration) {
		actions = append(actions, UpdateAction{
			"action":                         "setAutomatedReversalConfiguration",
			"automatedReversalConfiguration": src.AutomatedReversalConfiguration,
		})
	}

	// Translate and compare connector deployment.
	if src.ConnectorDeployment != nil {
		targetDeploymentID := src.ConnectorDeployment.ID
		if mapped, ok := deploymentMapping[src.ConnectorDeployment.ID]; ok {
			targetDeploymentID = mapped
		}
		tgtDepID := ""
		if tgt.ConnectorDeployment != nil {
			tgtDepID = tgt.ConnectorDeployment.ID
		}
		if targetDeploymentID != tgtDepID {
			actions = append(actions, UpdateAction{
				"action": "setConnectorDeployment",
				"connectorDeployment": Reference{
					ID:     targetDeploymentID,
					TypeID: "deployment",
				},
			})
		}
	}

	return actions
}

var nonAlphanumDash = regexp.MustCompile(`[^a-z0-9\-_]`)

// DeriveKey builds a stable commercetools key (2-256 chars, ^[A-Za-z0-9_-]+$)
// for a payment integration that has no explicit key. It combines the source ID
// with the sanitised name so that two integrations sharing the same display name
// still receive distinct derived keys.
func DeriveKey(id, name string) string {
	key := sanitiseKeySegment(id) + "-" + sanitiseKeySegment(name)
	// Collapse any runs of dashes that resulted from the concatenation.
	for strings.Contains(key, "--") {
		key = strings.ReplaceAll(key, "--", "-")
	}
	key = strings.Trim(key, "-")

	if len(key) < 2 {
		key = "pi-" + key
	}
	if len(key) > 256 {
		key = key[:256]
	}
	return key
}

// sanitiseKeySegment lowercases s and replaces any character that is not
// a–z, 0–9, or dash/underscore with a dash.
func sanitiseKeySegment(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	return nonAlphanumDash.ReplaceAllString(b.String(), "")
}
