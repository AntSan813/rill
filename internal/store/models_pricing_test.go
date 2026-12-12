package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestModelAndPricingCommitRejectsPartialEdits(t *testing.T) {
	db, _, alice, admin := admissionFixture(t)
	ctx := context.Background()
	settings, state, err := db.InitializeModelSettings(ctx, providers.Preview{}.Info(), providers.DisabledSpeech{}.Info(), admissionAt)
	if err != nil {
		t.Fatal(err)
	}
	prices, err := db.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state.Text = domain.ModelSelection{Provider: "openai", Model: "gpt-new-model"}
	prices.Rates = append(prices.Rates, usage.Rate{Provider: "openai", Model: state.Text.Model, Namespace: "fixture-endpoint", InputPerMillion: "1", OutputPerMillion: "3", CachedInputPerMillion: "0.1"})
	stale := prices
	stale.Version--
	if _, _, err := db.SaveModelSettingsAndPricing(ctx, settings.Revision, state, admin.AccountID, false, admissionAt, &stale); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale rates did not reject complete transaction", err)
	}
	current, _, err := db.ModelSettings(ctx)
	audits, auditErr := db.SystemSettingsRevisions(ctx, store.ProductionModelsSetting, 50)
	if err != nil || auditErr != nil || current.Revision != 1 || current.Text.Provider != "preview" || len(audits) != 0 {
		t.Fatal("price conflict left a model/audit edit", current, audits, err, auditErr)
	}
	if _, _, err := db.SaveModelSettingsAndPricing(ctx, settings.Revision, state, alice.AccountID, true, admissionAt, &prices); err == nil {
		t.Fatal("listener changed system policy through atomic prices")
	}
	updated, _, err := db.SaveModelSettingsAndPricing(ctx, settings.Revision, state, admin.AccountID, false, admissionAt, &prices)
	if err != nil || updated.Revision != 2 || updated.Text != state.Text {
		t.Fatal("valid atomic edit failed", updated, err)
	}
	storedPrices, err := db.PricingSettings(ctx)
	if err != nil || storedPrices.Version != prices.Version+1 || len(storedPrices.Rates) != len(prices.Rates) {
		t.Fatal("accepted model omitted price edit", storedPrices, err)
	}
	prices = storedPrices
	prices.Rates = append(prices.Rates, usage.Rate{Provider: "openai", Model: "gpt-unaccepted-model", InputPerMillion: "1", OutputPerMillion: "3", CachedInputPerMillion: "0.1"})
	if _, _, err := db.SaveModelSettingsAndPricing(ctx, 1, state, admin.AccountID, false, admissionAt, &prices); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale model revision did not reject complete edit", err)
	}
	final, err := db.PricingSettings(ctx)
	if err != nil || final.Version != storedPrices.Version || len(final.Rates) != len(storedPrices.Rates) {
		t.Fatal("model conflict changed pricing", final, err)
	}
}
