package sync_test

import (
	"testing"

	"github.com/commercetools/checkout-data-sync/internal/sync"
)

func TestApplicationFingerprint_EqualForIdenticalApps(t *testing.T) {
	a := sync.Application{
		ID: "a1", Version: 5, Key: "k", Name: "N", Mode: "CompleteFlow", Status: "Active",
		Countries: []string{"DE", "FR"},
	}
	b := sync.Application{
		// Different id/version/timestamps must not affect the fingerprint —
		// the migration diff only cares about content.
		ID: "b1", Version: 99, Key: "k", Name: "N", Mode: "CompleteFlow", Status: "Active",
		Countries: []string{"DE", "FR"},
	}
	if sync.ApplicationFingerprint(a) != sync.ApplicationFingerprint(b) {
		t.Error("fingerprints of content-equal apps must match")
	}
}

func TestApplicationFingerprint_ChangesWhenNameChanges(t *testing.T) {
	a := sync.Application{Key: "k", Name: "A", Status: "Active"}
	b := sync.Application{Key: "k", Name: "B", Status: "Active"}
	if sync.ApplicationFingerprint(a) == sync.ApplicationFingerprint(b) {
		t.Error("name change must alter fingerprint")
	}
}

func TestApplicationFingerprint_AgreementOrderIndependent(t *testing.T) {
	// BuildApplicationUpdateActions matches agreements by name (not position),
	// so the fingerprint must too — [A,B] and [B,A] must hash equal.
	a := sync.Application{Key: "k", Name: "N", Agreements: []sync.ApplicationAgreement{
		{Name: "terms", Type: "MandatoryCheckbox", Status: "Active"},
		{Name: "privacy", Type: "Text", Status: "Active"},
	}}
	b := sync.Application{Key: "k", Name: "N", Agreements: []sync.ApplicationAgreement{
		{Name: "privacy", Type: "Text", Status: "Active"},
		{Name: "terms", Type: "MandatoryCheckbox", Status: "Active"},
	}}
	if sync.ApplicationFingerprint(a) != sync.ApplicationFingerprint(b) {
		t.Error("fingerprint must be invariant to agreement ordering")
	}
}

func TestApplicationFingerprint_ChangesWhenAgreementTextChanges(t *testing.T) {
	a := sync.Application{Key: "k", Name: "N", Agreements: []sync.ApplicationAgreement{
		{Name: "terms", Type: "Text", Status: "Active", Text: sync.LocalizedString{"en": "v1"}},
	}}
	b := sync.Application{Key: "k", Name: "N", Agreements: []sync.ApplicationAgreement{
		{Name: "terms", Type: "Text", Status: "Active", Text: sync.LocalizedString{"en": "v2"}},
	}}
	if sync.ApplicationFingerprint(a) == sync.ApplicationFingerprint(b) {
		t.Error("agreement text change must alter fingerprint")
	}
}

func TestBuildApplicationUpdateActions_ShortCircuitsOnFingerprintMatch(t *testing.T) {
	// Two apps with identical content but different server-side metadata
	// (id/version) must diff to zero actions via the fingerprint fast path.
	src := &sync.Application{ID: "src", Version: 1, Key: "k", Name: "N", Status: "Active"}
	tgt := &sync.Application{ID: "tgt", Version: 12, Key: "k", Name: "N", Status: "Active"}
	if got := sync.BuildApplicationUpdateActions(src, tgt); len(got) != 0 {
		t.Errorf("expected 0 actions (fingerprint match), got %d: %v", len(got), got)
	}
}
