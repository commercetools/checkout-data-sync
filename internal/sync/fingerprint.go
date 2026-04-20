package sync

import (
	"crypto/sha256"
	"encoding/json"
	"sort"
)

// applicationFingerprintFields captures only the Application fields that
// BuildApplicationUpdateActions compares. Hashing this struct yields a
// stable fingerprint: two applications produce equal fingerprints iff
// BuildApplicationUpdateActions would emit no update actions.
type applicationFingerprintFields struct {
	Name                   string                  `json:"name"`
	Status                 string                  `json:"status"`
	Description            LocalizedString         `json:"description,omitempty"`
	Logo                   *ApplicationLogo        `json:"logo,omitempty"`
	Countries              []string                `json:"countries,omitempty"`
	AllowedOrigins         *AllowedOrigins         `json:"allowedOrigins,omitempty"`
	PaymentsConfiguration  *PaymentsConfiguration  `json:"paymentsConfiguration,omitempty"`
	DiscountsConfiguration *DiscountsConfiguration `json:"discountsConfiguration,omitempty"`
	Agreements             []agreementFingerprint  `json:"agreements,omitempty"`
}

type agreementFingerprint struct {
	Name   string          `json:"name"`
	Type   string          `json:"type"`
	Status string          `json:"status"`
	Text   LocalizedString `json:"text,omitempty"`
}

// ApplicationFingerprint returns a SHA-256 hash over the diff-sensitive
// fields of an application. Two apps produce the same fingerprint if and
// only if BuildApplicationUpdateActions would emit zero update actions —
// letting callers short-circuit the 8 reflect.DeepEqual calls in the common
// "nothing changed" case.
//
// Agreements are sorted by name before hashing because the diff builder
// matches them by name (not by position); this keeps fingerprint equality
// aligned with the builder's semantics.
func ApplicationFingerprint(a Application) [32]byte {
	f := applicationFingerprintFields{
		Name:                   a.Name,
		Status:                 a.Status,
		Description:            a.Description,
		Logo:                   a.Logo,
		Countries:              a.Countries,
		AllowedOrigins:         a.AllowedOrigins,
		PaymentsConfiguration:  a.PaymentsConfiguration,
		DiscountsConfiguration: a.DiscountsConfiguration,
	}
	if len(a.Agreements) > 0 {
		f.Agreements = make([]agreementFingerprint, len(a.Agreements))
		for i, ag := range a.Agreements {
			f.Agreements[i] = agreementFingerprint{
				Name:   ag.Name,
				Type:   ag.Type,
				Status: ag.Status,
				Text:   ag.Text,
			}
		}
		sort.Slice(f.Agreements, func(i, j int) bool {
			return f.Agreements[i].Name < f.Agreements[j].Name
		})
	}
	b, _ := json.Marshal(f)
	return sha256.Sum256(b)
}
