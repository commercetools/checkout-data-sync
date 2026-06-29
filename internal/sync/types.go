// Package sync provides types and logic for migrating commercetools Checkout
// resources between projects.
package sync

// LocalizedString maps language tags to translated text (e.g. {"en": "Hello"}).
type LocalizedString map[string]string

// LocalizedUrl maps language tags to URLs (e.g. {"en": "https://example.com/logo.svg"}).
type LocalizedUrl map[string]string

// ---- Application types -------------------------------------------------------

// ApplicationLogo holds the logo URL for an application.
type ApplicationLogo struct {
	URL string `json:"url"`
}

// AllowedOrigins controls which origins may embed the checkout.
type AllowedOrigins struct {
	AllowAll bool     `json:"allowAll"`
	Origins  []string `json:"origins,omitempty"`
}

// PaymentsConfiguration holds payment-related settings for an application.
type PaymentsConfiguration struct {
	PaymentReturnURL           string `json:"paymentReturnUrl,omitempty"`
	ActivePaymentComponentType string `json:"activePaymentComponentType,omitempty"`
}

// DiscountsConfiguration controls discount behaviour.
type DiscountsConfiguration struct {
	AllowDiscounts bool `json:"allowDiscounts"`
}

// ApplicationAgreement is an agreement as returned by the API (includes server-assigned id).
type ApplicationAgreement struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Status string          `json:"status"`
	Text   LocalizedString `json:"text,omitempty"`
}

// ApplicationAgreementDraft is used when creating / updating agreements.
type ApplicationAgreementDraft struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Status string          `json:"status,omitempty"`
	Text   LocalizedString `json:"text,omitempty"`
}

// Application is the full application resource returned by the API.
type Application struct {
	ID                     string                  `json:"id"`
	Version                int                     `json:"version"`
	CreatedAt              string                  `json:"createdAt"`
	LastModifiedAt         string                  `json:"lastModifiedAt"`
	Key                    string                  `json:"key"`
	Name                   string                  `json:"name"`
	Status                 string                  `json:"status"`
	Mode                   string                  `json:"mode"`
	Description            LocalizedString         `json:"description,omitempty"`
	Logo                   *ApplicationLogo        `json:"logo,omitempty"`
	Countries              []string                `json:"countries,omitempty"`
	AllowedOrigins         *AllowedOrigins         `json:"allowedOrigins,omitempty"`
	PaymentsConfiguration  *PaymentsConfiguration  `json:"paymentsConfiguration,omitempty"`
	DiscountsConfiguration *DiscountsConfiguration `json:"discountsConfiguration,omitempty"`
	Agreements             []ApplicationAgreement  `json:"agreements,omitempty"`
}

// ApplicationDraft is the request body for creating an application.
type ApplicationDraft struct {
	Key                    string                      `json:"key"`
	Name                   string                      `json:"name"`
	Mode                   string                      `json:"mode"`
	Status                 string                      `json:"status,omitempty"`
	Description            LocalizedString             `json:"description,omitempty"`
	Logo                   *ApplicationLogo            `json:"logo,omitempty"`
	Countries              []string                    `json:"countries,omitempty"`
	AllowedOrigins         *AllowedOrigins             `json:"allowedOrigins,omitempty"`
	PaymentsConfiguration  *PaymentsConfiguration      `json:"paymentsConfiguration,omitempty"`
	DiscountsConfiguration *DiscountsConfiguration     `json:"discountsConfiguration,omitempty"`
	Agreements             []ApplicationAgreementDraft `json:"agreements,omitempty"`
}

// ApplicationsPage is the paged query response for applications.
type ApplicationsPage struct {
	Limit   int           `json:"limit"`
	Offset  int           `json:"offset"`
	Count   int           `json:"count"`
	Total   int           `json:"total"`
	Results []Application `json:"results"`
}

// ---- Payment Integration types -----------------------------------------------

// Reference is a generic commercetools resource reference.
type Reference struct {
	ID     string `json:"id"`
	TypeID string `json:"typeId"`
}

// DisplayInfo holds localised UI strings for a payment integration.
type DisplayInfo struct {
	Label         LocalizedString `json:"label,omitempty"`
	LogoURL       LocalizedUrl    `json:"logoUrl,omitempty"`
	Description   LocalizedString `json:"description,omitempty"`
	PayButtonText LocalizedString `json:"payButtonText,omitempty"`
}

// SortingInfo controls the display priority of a payment integration.
type SortingInfo struct {
	Priority int `json:"priority"`
}

// AutomatedReversalConfiguration configures automated reversal behaviour.
type AutomatedReversalConfiguration struct {
	Status    string `json:"status"`
	Predicate string `json:"predicate,omitempty"`
}

// PaymentIntegration is the full payment integration resource returned by the API.
type PaymentIntegration struct {
	ID                             string                          `json:"id"`
	Version                        int                             `json:"version"`
	CreatedAt                      string                          `json:"createdAt"`
	LastModifiedAt                 string                          `json:"lastModifiedAt"`
	Key                            string                          `json:"key,omitempty"`
	Type                           string                          `json:"type"`
	Status                         string                          `json:"status"`
	Name                           string                          `json:"name"`
	Application                    Reference                       `json:"application"`
	ConnectorDeployment            *Reference                      `json:"connectorDeployment,omitempty"`
	ComponentType                  string                          `json:"componentType,omitempty"`
	Predicate                      string                          `json:"predicate,omitempty"`
	DisplayInfo                    *DisplayInfo                    `json:"displayInfo,omitempty"`
	SortingInfo                    *SortingInfo                    `json:"sortingInfo,omitempty"`
	AutomatedReversalConfiguration *AutomatedReversalConfiguration `json:"automatedReversalConfiguration,omitempty"`
}

// PaymentIntegrationDraft is the request body for creating a payment integration.
type PaymentIntegrationDraft struct {
	Key                            string                          `json:"key"`
	Type                           string                          `json:"type"`
	Name                           string                          `json:"name,omitempty"`
	Status                         string                          `json:"status,omitempty"`
	Application                    Reference                       `json:"application"`
	ConnectorDeployment            *Reference                      `json:"connectorDeployment,omitempty"`
	ComponentType                  string                          `json:"componentType,omitempty"`
	Predicate                      string                          `json:"predicate,omitempty"`
	DisplayInfo                    *DisplayInfo                    `json:"displayInfo,omitempty"`
	SortingInfo                    *SortingInfo                    `json:"sortingInfo,omitempty"`
	AutomatedReversalConfiguration *AutomatedReversalConfiguration `json:"automatedReversalConfiguration,omitempty"`
}

// PaymentIntegrationsPage is the paged query response for payment integrations.
type PaymentIntegrationsPage struct {
	Limit   int                  `json:"limit"`
	Offset  int                  `json:"offset"`
	Count   int                  `json:"count"`
	Total   int                  `json:"total"`
	Results []PaymentIntegration `json:"results"`
}

// ---- Connect API — Deployment types ------------------------------------------

// DeploymentRepository holds the GitHub repository URL and tag for a connector.
type DeploymentRepository struct {
	URL string `json:"url"`
	Tag string `json:"tag"`
}

// DeploymentConnector is the connector embedded in a Deployment response.
type DeploymentConnector struct {
	Repository DeploymentRepository `json:"repository"`
}

// Deployment is a Connect API deployment resource.
type Deployment struct {
	ID        string              `json:"id"`
	Connector DeploymentConnector `json:"connector"`
	Status    string              `json:"status"`
}

// DeploymentsPage is the paged query response for deployments.
type DeploymentsPage struct {
	Limit   int          `json:"limit"`
	Offset  int          `json:"offset"`
	Count   int          `json:"count"`
	Total   int          `json:"total"`
	Results []Deployment `json:"results"`
}

// ---- Update helpers ----------------------------------------------------------

// UpdateRequest is the versioned update body used by commercetools.
type UpdateRequest struct {
	Version int            `json:"version"`
	Actions []UpdateAction `json:"actions"`
}

// UpdateAction is a single polymorphic update action.
type UpdateAction map[string]interface{}
