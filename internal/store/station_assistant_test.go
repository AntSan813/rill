package store

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
	"testing"
	"time"
)

func TestStationSetupStoredLegacyDurationCanStillApply(t *testing.T) {
	db, station, account, at := stationSetupStoreFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	input, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, domain.StationSetupRequest{RequestID: "legacy-duration", SettingsVersion: station.SettingsVersion, Prompt: "Explain research."}, domain.ProviderInfo{}, at)
	if err != nil {
		t.Fatal(err)
	}
	work := auth.WithStationAssistant(ctx, input.Scope)
	if err = db.CompleteStationSuggestion(work, station.ID, input.Suggestion.ID, setupProposal(), at); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("UPDATE station_setup_suggestions SET data=json_set(data,'$.proposal.max_segment_seconds',120) WHERE id=?", input.Suggestion.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := db.StationSuggestion(ctx, station.ID, input.Suggestion.ID, account.ListenerID, at)
	if err != nil || stored.Proposal == nil {
		t.Fatalf("legacy stored proposal unreadable: %+v %v", stored, err)
	}
	raw, err := json.Marshal(stored.Proposal)
	if err != nil || stored.Proposal.MaxSegmentSeconds != 120 {
		t.Fatalf("legacy duration was lost from the compatible proposal: %s %v", raw, err)
	}
	policy := station.CurationSettings()
	legacyMax, legacyLong := policy.MaxSegmentSeconds, policy.LongFormSeconds
	policy.AllowedFormats, policy.PreferredDepth = stored.Proposal.AllowedFormats, stored.Proposal.PreferredDepth
	station.Name, station.Description, station.Curation, station.UpdatedAt = stored.Proposal.Name, stored.Proposal.Description, &policy, at
	scope := input.Scope
	scope.Applying = true
	saved, err := db.SaveChannel(auth.WithStationAssistant(ctx, scope), station, station.SettingsVersion)
	if err != nil || saved.CurationSettings().MaxSegmentSeconds != legacyMax || saved.CurationSettings().LongFormSeconds != legacyLong {
		t.Fatalf("legacy proposal did not apply while preserving stored limits: %+v %v", saved, err)
	}
}

func setupProposal() domain.StationSetupProposal {
	return domain.StationSetupProposal{Name: "A science corner", Description: "Explain research carefully.", SourceIDs: []string{}, TopicIDs: []string{}, AllowedFormats: []string{domain.FormatSolo}, PreferredDepth: "brief", Explanation: "A concise solo format fits this purpose."}
}

func TestStationSetupNewRecordPassesPreviousValidator(t *testing.T) {
	db, station, account, at := stationSetupStoreFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	policy := station.CurationSettings()
	policy.MaxSegmentSeconds = 360
	station.Curation = &policy
	var err error
	station, err = db.SaveChannel(ctx, station, station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	input, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, domain.StationSetupRequest{RequestID: "rollback-reader", SettingsVersion: station.SettingsVersion, Prompt: "Explain research."}, domain.ProviderInfo{}, at)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CompleteStationSuggestion(auth.WithStationAssistant(ctx, input.Scope), station.ID, input.Suggestion.ID, setupProposal(), at); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err = db.db.QueryRow("SELECT data FROM station_setup_suggestions WHERE id=?", input.Suggestion.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	// Decode the actual persisted bytes as the previous binary did. Its
	// validator copied this required duration into the saved curation policy
	// and rejected zero or a value outside 60..600 seconds.
	var oldRecord struct {
		Proposal struct {
			domain.StationSetupProposal
			MaxSegmentSeconds int `json:"max_segment_seconds"`
		} `json:"proposal"`
	}
	if err = json.Unmarshal(raw, &oldRecord); err != nil {
		t.Fatal(err)
	}
	oldPolicy := input.Channel.CurationSettings()
	oldPolicy.MaxSegmentSeconds = oldRecord.Proposal.MaxSegmentSeconds
	if oldPolicy.MaxSegmentSeconds < 60 || oldPolicy.MaxSegmentSeconds > 600 || !oldPolicy.Valid() {
		t.Fatalf("previous validator rejects new stored proposal: %s", raw)
	}
	if oldRecord.Proposal.MaxSegmentSeconds != input.Channel.CurationSettings().MaxSegmentSeconds {
		t.Fatalf("proposal duration %d did not retain pinned %d", oldRecord.Proposal.MaxSegmentSeconds, input.Channel.CurationSettings().MaxSegmentSeconds)
	}
	if err = domain.ValidateStationSetupProposal(oldRecord.Proposal.StationSetupProposal, input.Channel, input.Sources, input.Topics); err != nil {
		t.Fatalf("previous proposal fields are invalid: %v", err)
	}
}
func TestStationSetupExactReceiptRecoveryAndExplicitApplication(t *testing.T) {
	db, station, account, at := stationSetupStoreFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	request := domain.StationSetupRequest{RequestID: "setup-exact", SettingsVersion: station.SettingsVersion, Prompt: "Help me explain science."}
	input, started, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, request, domain.ProviderInfo{Name: "fixture", Mode: "generated"}, at)
	if err != nil || !started {
		t.Fatal(err)
	}
	retry, fresh, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, request, domain.ProviderInfo{}, at)
	if err != nil || fresh || retry.Suggestion.ID != input.Suggestion.ID {
		t.Fatal("duplicate claim", err)
	}
	changed := request
	changed.Prompt = "Different purpose"
	if _, _, err = db.StartStationSuggestion(ctx, station.ID, account.ListenerID, changed, domain.ProviderInfo{}, at); !errors.Is(err, ErrStationSetupChanged) {
		t.Fatal("changed exact request accepted", err)
	}
	work := auth.WithStationAssistant(ctx, input.Scope)
	if err = db.CompleteStationSuggestion(work, station.ID, input.Suggestion.ID, setupProposal(), at); err != nil {
		t.Fatal(err)
	}
	live, _ := db.Channel(ctx, station.ID)
	if live.Name != station.Name || live.SettingsVersion != station.SettingsVersion {
		t.Fatal("suggestion changed station automatically")
	}
	scope := input.Scope
	scope.Applying = true
	apply := auth.WithStationAssistant(ctx, scope)
	live.Name = "Edited science corner"
	live.UpdatedAt = at
	policy := live.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatSolo}
	live.Curation = &policy
	saved, err := db.SaveChannel(apply, live, station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Visibility != "private" || !saved.ManualPublication() || saved.SourceMode != domain.SourcesOriginalOnly {
		t.Fatal("application changed access or workflow")
	}
	if _, err = db.SaveChannel(apply, live, station.SettingsVersion); !errors.Is(err, ErrConflict) {
		t.Fatal("stale application overwrote settings", err)
	}
	request.RequestID = "interrupt"
	request.SettingsVersion = saved.SettingsVersion
	pending, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, request, domain.ProviderInfo{}, at)
	if err != nil {
		t.Fatal(err)
	}
	var sequence int
	var databaseName, filename string
	if err = db.db.QueryRow("PRAGMA database_list").Scan(&sequence, &databaseName, &filename); err != nil {
		t.Fatal(err)
	}
	operator, err := Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	inspected, err := operator.StationSuggestion(ctx, station.ID, pending.Suggestion.ID, account.ListenerID, at)
	operator.Close()
	if err != nil || inspected.Status != "running" {
		t.Fatal("opening SQLite invalidated pending assistant", err)
	}
	if err = db.RecoverStationSuggestions(ctx, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	retried, started, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, request, domain.ProviderInfo{}, at)
	if err != nil || started || retried.Suggestion.Status != "failed" || retried.Suggestion.Error.Code != "generation_interrupted" || retried.Suggestion.ID != pending.Suggestion.ID {
		t.Fatal("startup recovery restarted work", err)
	}
}
func TestStationSetupAccountEpochSettingsAndSourceModeFences(t *testing.T) {
	for _, trigger := range []string{"epoch", "settings", "original-source"} {
		t.Run(trigger, func(t *testing.T) {
			db, station, account, at := stationSetupStoreFixture(t)
			ctx := auth.WithPrincipal(context.Background(), account.Principal)
			input, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, domain.StationSetupRequest{RequestID: "fence", SettingsVersion: station.SettingsVersion, Prompt: "Help."}, domain.ProviderInfo{}, at)
			if err != nil {
				t.Fatal(err)
			}
			work := auth.WithStationAssistant(ctx, input.Scope)
			proposal := setupProposal()
			switch trigger {
			case "epoch":
				if _, err = db.db.Exec("UPDATE accounts SET credential_version=credential_version+1 WHERE id=?", account.AccountID); err != nil {
					t.Fatal(err)
				}
			case "settings":
				station.Name = "New settings"
				if _, err = db.SaveChannel(ctx, station, station.SettingsVersion); err != nil {
					t.Fatal(err)
				}
			case "original-source":
				proposal.SourceIDs = []string{"invented"}
			}
			if trigger != "original-source" {
				_, admissionErr := db.ReserveAttempt(work, usage.Operation{StationID: station.ID, Provider: "fixture", Model: "fixture", Namespace: "fixture"}, 2, at, true, usage.Running{})
				expected := ErrConflict
				if trigger == "epoch" {
					expected = ErrCreatorCredential
				}
				if !errors.Is(admissionErr, expected) {
					t.Fatal("changed authorization not fenced before charge", admissionErr)
				}
			}
			if err = db.CompleteStationSuggestion(work, station.ID, input.Suggestion.ID, proposal, at); err == nil {
				t.Fatal("stale or unauthorized result saved")
			}
		})
	}
}

func stationSetupStoreFixture(t *testing.T) (*Store, domain.Channel, auth.Account, time.Time) {
	t.Helper()
	db, station, account, at := tokenFixture(t)
	limits := &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: account.AccountID, BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err := db.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Limits: limits}, 1); err != nil {
		t.Fatal(err)
	}
	return db, station, account, at
}
func TestStationSetupOriginalFundingWindowFencesReservationButRetainsAdmittedResult(t *testing.T) {
	db, station, account, at := stationSetupStoreFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	input, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, domain.StationSetupRequest{RequestID: "original-window", SettingsVersion: station.SettingsVersion, Prompt: "Help."}, domain.ProviderInfo{}, at)
	if err != nil {
		t.Fatal(err)
	}
	work := auth.WithStationAssistant(ctx, input.Scope)
	policy, _ := db.ProductionPolicy(ctx)
	policy.Limits.PeriodStart = at
	policy.Limits.PeriodEnd = at.Add(2 * time.Hour)
	if _, err = db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	pricing, err := db.PricingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pricing.Rates = append(pricing.Rates, usage.Rate{Provider: "fixture", Model: "fixture", Namespace: "fixture", InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	if _, err = db.SavePricing(ctx, pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	_, err = db.ReserveAttempt(work, usage.Operation{StationID: station.ID, Provider: "fixture", Model: "fixture", Namespace: "fixture", RequestTokens: &usage.Tokens{Input: 10, Output: 10}}, 2, at, true, usage.Running{})
	if blocked, ok := usage.Blocked(err); !ok || blocked.Code != "production_period_inactive" {
		t.Fatal("helper moved to replacement funding", err)
	}
	events, _ := db.UsageEvents(ctx, at.Add(-time.Hour), station.ID)
	if len(events) != 0 {
		t.Fatal("replacement window charged")
	}
	if err = db.CompleteStationSuggestion(work, station.ID, input.Suggestion.ID, setupProposal(), at); err != nil {
		t.Fatal("admitted result was discarded solely for funding replacement", err)
	}
}

func TestStationSetupCatalogOwnerScopeAndChangedSourceFence(t *testing.T) {
	db, station, account, at := stationSetupStoreFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	sources := []domain.Source{}
	for _, owner := range []string{"", account.ListenerID, "other-owner"} {
		source, err := db.SaveSource(ctx, domain.Source{Name: "Permitted fixture", URL: "https://fixture.example/" + owner + "/feed", Kind: "rss", Categories: []string{"Science"}, Access: "public", Enabled: true, OwnerID: owner}, 0, at)
		if err != nil {
			t.Fatal(err)
		}
		sources = append(sources, source)
	}
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Science", Enabled: true, Keywords: []string{"science"}}, 0, at)
	if err != nil {
		t.Fatal(err)
	}
	station.SourceMode = domain.SourcesCatalog
	station.TopicIDs = []string{topic.ID}
	station.SourceIDs = []string{sources[0].ID, sources[1].ID}
	station.Labels = []string{topic.Name}
	station, err = db.SaveChannel(ctx, station, station.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	input, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, domain.StationSetupRequest{RequestID: "catalog-fence", SettingsVersion: station.SettingsVersion, Prompt: "Explain science."}, domain.ProviderInfo{}, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(input.Sources) != 2 || len(input.Topics) != 1 {
		t.Fatalf("wrong authorized catalog: %+v", input.Sources)
	}
	proposal := setupProposal()
	proposal.SourceIDs = []string{sources[2].ID}
	proposal.TopicIDs = []string{topic.ID}
	work := auth.WithStationAssistant(ctx, input.Scope)
	if err = db.CompleteStationSuggestion(work, station.ID, input.Suggestion.ID, proposal, at); !errors.Is(err, ErrStationSetupInvalid) {
		t.Fatal("foreign source accepted", err)
	}
	proposal.SourceIDs = []string{sources[1].ID}
	source := sources[1]
	source.Enabled = false
	if _, err = db.SaveSource(ctx, source, source.Version, at); err != nil {
		t.Fatal(err)
	}
	if err = db.CompleteStationSuggestion(work, station.ID, input.Suggestion.ID, proposal, at); !errors.Is(err, ErrConflict) {
		t.Fatal("changed permitted catalog not fenced", err)
	}
}

func TestWeeklyStationSetupUsesCurrentWeekAndFencesOldRequest(t *testing.T) {
	db, station, account, at := stationSetupStoreFixture(t)
	ctx := auth.WithPrincipal(context.Background(), account.Principal)
	policy, _ := db.ProductionPolicy(ctx)
	policy.Weekly = &usage.WeeklyLimits{Timezone: "America/New_York", DefaultStationMicroUSD: 1_000_000, SharedMicroUSD: 1_000_000, Stations: []usage.WeeklyStationLimit{{StationID: station.ID, AdminMicroUSD: 1_000_000}}}
	if _, err := db.SaveProductionPolicy(ctx, policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	later := at.Add(2 * time.Hour)
	input, _, err := db.StartStationSuggestion(ctx, station.ID, account.ListenerID, domain.StationSetupRequest{RequestID: "weekly-setup", SettingsVersion: station.SettingsVersion, Prompt: "Help."}, domain.ProviderInfo{}, later)
	if err != nil {
		t.Fatal(err)
	}
	start, end := policy.Window(later)
	if !input.FundingStart.Equal(start) || !input.FundingEnd.Equal(end) {
		t.Fatal("pinned expired legacy dates", input.FundingStart, input.FundingEnd)
	}
	work := auth.WithStationAssistant(ctx, input.Scope)
	if err := checkStationSuggestionFunding(work, db.db, station.ID, later); err != nil {
		t.Fatal("new request blocked by expired legacy funding", err)
	}
	if err := checkStationSuggestionFunding(work, db.db, station.ID, end); err == nil {
		t.Fatal("old request consumed replacement week")
	}
}
