package domain_test

import (
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestSourceConfigurationScopeIsIndependentOfStationPublicationAudience(t *testing.T) {
	catalog := domain.Source{Enabled: true}
	owned := domain.Source{OwnerID: "alice", Enabled: true}
	if !domain.SourceVisible(catalog, "bob") || domain.SourceEditable(catalog, "bob", false) || !domain.SourceEditable(catalog, "operator", true) {
		t.Fatal("catalog visibility/editability changed")
	}
	if !domain.SourceVisible(owned, "alice") || !domain.SourceEditable(owned, "alice", false) || domain.SourceVisible(owned, "bob") || domain.SourceEditable(owned, "bob", false) {
		t.Fatal("owned configuration escaped its actor boundary")
	}
	// Operator authority covers the shared catalog, never another listener's own feed.
	if domain.SourceVisible(owned, "operator") || domain.SourceEditable(owned, "operator", true) {
		t.Fatal("an administrator reached another listener's own feed")
	}
	if !domain.SourceUsable(catalog, "bob") || !domain.SourceUsable(owned, "alice") || domain.SourceUsable(owned, "bob") || domain.SourceUsable(owned, "") {
		t.Fatal("station eligibility used the listener or operator identity")
	}
	owned.Enabled = false
	if domain.SourceUsable(owned, "alice") || !domain.SourceVisible(owned, "alice") {
		t.Fatal("disabled configuration lost history visibility or remained eligible")
	}
}
