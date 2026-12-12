package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type forbiddenModelTransport struct{ calls int }

func (transport *forbiddenModelTransport) RoundTrip(*http.Request) (*http.Response, error) {
	transport.calls++
	return nil, errors.New("startup fixture forbids provider calls")
}

func TestStartupRestoresSavedModelsAndAuditsEndpointIdentityBeforeJobs(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "restored-models.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	transport := &forbiddenModelTransport{}
	client := &http.Client{Transport: transport}
	config := providers.Config{TextProvider: "preview", SpeechProvider: "openai", SpeechModel: "configured-speech", OpenAIKey: "fixture", OpenAIBaseURL: "https://original-fixture.example/v1"}
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	first, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at)
	if err != nil {
		t.Fatal(err)
	}
	settings, state, err := db.ModelSettings(ctx)
	if err != nil || settings.Revision != 1 || first.Current().Revision != 1 {
		t.Fatal("initial settings not seeded once", settings, err)
	}
	initialScheduling, initialSpeech := state.SchedulingText, first.Current().Speech.Info()
	newPair, err := first.Prepare(providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAITextModel}, providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAISpeechModel})
	if err != nil {
		t.Fatal(err)
	}
	state, err = state.WithSelections(providers.Selection(newPair.Text.Info()), providers.Selection(newPair.Speech.Info()), newPair.Speech.Info())
	if err != nil {
		t.Fatal(err)
	}
	settings, state, err = db.SaveModelSettings(ctx, 1, state, "", true, at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Process defaults may change, but stored selections remain authoritative.
	config.TextProvider, config.SpeechProvider = "preview", "none"
	config.OpenAIBaseURL = "https://replacement-fixture.example/v1"
	second, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	settings, _, err = db.ModelSettings(ctx)
	if err != nil || settings.Revision != 2 || second.Current().Revision != 2 {
		t.Fatal("standby startup rewrote saved model identity", settings, err)
	}
	if err := (&api.Server{Store: db, Models: second}).RestoreLeaderModels(ctx, at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	settings, state, err = db.ModelSettings(ctx)
	if err != nil || settings.Revision != 3 || second.Current().Revision != 3 || second.Current().Text.Info().Model != providers.DefaultOpenAITextModel || second.Current().Speech.Info().Model != providers.DefaultOpenAISpeechModel || state.SchedulingText != initialScheduling || len(state.SpeechIdentities) != 3 || state.SpeechIdentities[0] != initialSpeech {
		t.Fatal("restore changed selection/baseline or dropped retained identity", settings, state, err)
	}
	revisions, err := db.SystemSettingsRevisions(ctx, store.ProductionModelsSetting, 50)
	if err != nil || len(revisions) != 2 || revisions[0].ActorID != "system-startup" || revisions[0].Action != "runtime-identity" {
		t.Fatal("startup identity registration unaudited", revisions, err)
	}
	third, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at.Add(3*time.Minute))
	if err != nil || third.Current().Revision != 3 {
		t.Fatal("unchanged startup created another revision", err)
	}
	config.OpenAIKey = ""
	if _, err := loadModelRuntime(ctx, db, providers.NewRegistry(), config, client, nil, at.Add(4*time.Minute)); !errors.Is(err, providers.ErrModelNotReady) {
		t.Fatal("missing saved credentials silently substituted preview", err)
	}
	if transport.calls != 0 {
		t.Fatal("startup/restore called a provider", transport.calls)
	}
}

func TestLeaderAcquisitionRestoresSettingsSavedDuringStandby(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "standby.sqlite")
	blue, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blue.Close()
	green, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer green.Close()
	transport := &forbiddenModelTransport{}
	client := &http.Client{Transport: transport}
	config := providers.Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture"}
	at := time.Now().UTC()
	runtime, err := loadModelRuntime(ctx, green, providers.NewRegistry(), config, client, nil, at)
	if err != nil {
		t.Fatal(err)
	}
	_, state, err := blue.ModelSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	state.Text = providers.ModelSelection{Provider: "openai", Model: providers.DefaultOpenAITextModel}
	saved, _, err := blue.SaveModelSettings(ctx, 1, state, "", true, at)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.Current().Revision == saved.Revision {
		t.Fatal("fixture did not leave standby stale")
	}
	for range 2 {
		if err := (&api.Server{Store: green, Models: runtime}).RestoreLeaderModels(ctx, at); err != nil {
			t.Fatal("leadership acquisition remained stuck on standby settings", err)
		}
		if runtime.Current().Revision != saved.Revision || runtime.Current().Text.Info().Model != providers.DefaultOpenAITextModel {
			t.Fatal("leader retained stale model settings")
		}
	}
	if transport.calls != 0 {
		t.Fatal("leader configuration refresh called a provider")
	}
}
