package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type instructionHistoryEntry struct {
	Revision               int64     `json:"revision"`
	At                     time.Time `json:"at"`
	ActorID                string    `json:"actor_id"`
	ActorLabel             string    `json:"actor_label"`
	AdditionalInstructions string    `json:"additional_instructions"`
}

type instructionHistoryProvider struct{ calls *atomic.Int32 }

func (p instructionHistoryProvider) Info() providers.Info { return (providers.Preview{}).Info() }
func (p instructionHistoryProvider) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	p.calls.Add(1)
	return nil, errors.New("generation is forbidden in instruction history")
}

func readInstructionHistory(t *testing.T, body []byte) map[domain.AIRole][]instructionHistoryEntry {
	t.Helper()
	var value struct {
		History map[domain.AIRole][]instructionHistoryEntry `json:"instruction_history"`
	}
	if err := json.Unmarshal(body, &value); err != nil || len(value.History) != len(domain.TextRoles()) {
		t.Fatalf("missing instruction history projection: %s (%v)", body, err)
	}
	for _, role := range domain.TextRoles() {
		if value.History[role] == nil {
			t.Fatalf("%s history must be an array", role)
		}
	}
	return value.History
}

func TestModelInstructionHistoryPreservesTextChangeActorsAndResets(t *testing.T) {
	f := invitedFixture(t)
	var calls atomic.Int32
	client := &http.Client{Transport: productionTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("provider requests are forbidden in instruction history")
	})}
	attachModelRuntime(t, f.server, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, client)
	first, err := f.server.Auth.CreateAccount(context.Background(), "prompt-editor-first", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.server.Auth.CreateAccount(context.Background(), "prompt-editor-second", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	settings, state, err := f.server.Store.ModelSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var generations atomic.Int32
	registry := providers.NewRegistry()
	registry.RegisterText("preview", func(providers.Config, *http.Client) (providers.TextProvider, error) {
		return instructionHistoryProvider{calls: &generations}, nil
	})
	runtime, err := providers.NewRuntime(registry, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, client, f.server.Store, f.server.Production, settings, state)
	if err != nil {
		t.Fatal(err)
	}
	f.server.Models, f.server.Producer.Models, f.server.Audio.Models = runtime, runtime, runtime
	save := func(actor string, minute int) {
		t.Helper()
		settings, state, err = f.server.Store.SaveModelSettings(context.Background(), settings.Revision, state, actor, false, now.Add(time.Duration(minute)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
	}
	state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {AdditionalInstructions: "Keep the first exact wording."}}
	save(first.AccountID, 1)
	attempts := 2
	state.SpeechRetries = &domain.RetryOverrides{MaxAttempts: &attempts}
	save(second.AccountID, 2)
	state.Roles[domain.RoleWriter] = domain.RoleModelSettings{AdditionalInstructions: "Use the second wording.\nKeep this newline."}
	state.Roles[domain.RoleReviewer] = domain.RoleModelSettings{AdditionalInstructions: "Check source dates."}
	save(second.AccountID, 3)
	state.Roles[domain.RoleWriter] = domain.RoleModelSettings{}
	save(first.AccountID, 4)
	save(second.AccountID, 5)
	if settings.Revision != 5 {
		t.Fatal("a no-op produced a new instruction revision", settings.Revision)
	}

	forged := map[string]string{"X-FinalFM-Admin": "true"}
	for _, blocked := range []struct {
		cookie *http.Cookie
		status int
	}{{nil, 401}, {f.aliceCookie, 403}} {
		response := secureRequest(t, f.handler, blocked.cookie, "GET", modelSettingsPath, nil, blocked.status, forged)
		if strings.Contains(response.Body.String(), "exact wording") || strings.Contains(response.Body.String(), "instruction_history") {
			t.Fatal("instruction history reached a non-administrator", response.Body.String())
		}
	}
	cookie := loginCookie(t, f.server, f.handler, first)
	response := secureRequest(t, f.handler, cookie, "GET", modelSettingsPath, nil, 200, nil)
	if response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("administrator prompt history became cacheable")
	}
	history := readInstructionHistory(t, response.Body.Bytes())
	want := []instructionHistoryEntry{
		{Revision: 5, At: now.Add(4 * time.Minute), ActorID: first.AccountID, ActorLabel: first.Handle},
		{Revision: 4, At: now.Add(3 * time.Minute), ActorID: second.AccountID, ActorLabel: second.Handle, AdditionalInstructions: "Use the second wording.\nKeep this newline."},
		{Revision: 2, At: now.Add(time.Minute), ActorID: first.AccountID, ActorLabel: first.Handle, AdditionalInstructions: "Keep the first exact wording."},
	}
	if domain.JSONHash(history[domain.RoleWriter]) != domain.JSONHash(want) {
		t.Fatalf("history attributed unchanged text to another save or omitted reset:\ngot  %#v\nwant %#v", history[domain.RoleWriter], want)
	}
	if got := history[domain.RoleReviewer]; len(got) != 1 || got[0].Revision != 4 || got[0].AdditionalInstructions != "Check source dates." || got[0].ActorID != second.AccountID {
		t.Fatal("role history was mixed with another operation", got)
	}
	for _, role := range domain.TextRoles()[2:] {
		if len(history[role]) != 0 {
			t.Fatal("unchanged role acquired instruction history", role, history[role])
		}
	}
	for _, forbidden := range []string{"speech_identities", "scheduling_text", `"target":`, `"action":`, `"data":`} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatal("history exposed raw settings audit data", forbidden)
		}
	}
	audits, err := f.server.Store.SystemSettingsRevisions(context.Background(), store.ProductionModelsSetting, 50)
	if err != nil || len(audits) != 4 || calls.Load() != 0 || generations.Load() != 0 {
		t.Fatal("history read wrote an audit or called a provider", len(audits), calls.Load(), generations.Load(), err)
	}
}

func TestModelInstructionHistoryLimitsChangesAndOmitsUnknownPredecessor(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil)
	ctx := context.Background()
	settings, state, err := s.Store.ModelSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	save := func() {
		t.Helper()
		settings, state, err = s.Store.SaveModelSettings(ctx, settings.Revision, state, "", true, now.Add(time.Duration(settings.Revision)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 10; i++ {
		state.Roles = map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: {AdditionalInstructions: fmt.Sprintf("Saved instruction %d", i)}}
		save()
	}
	denied := request(t, h, "GET", modelSettingsPath, nil, 403)
	if strings.Contains(denied.Body.String(), "Saved instruction") || strings.Contains(denied.Body.String(), "instruction_history") {
		t.Fatal("local history read bypassed administrator mode", denied.Body.String())
	}
	admin := map[string]string{"X-FinalFM-Admin": "true", "Origin": "http://localhost:5173"}
	response := secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin)
	history := readInstructionHistory(t, response.Body.Bytes())
	if len(history[domain.RoleWriter]) != 5 {
		t.Fatal("prompt history did not retain exactly five recent changes", history[domain.RoleWriter])
	}
	for i, entry := range history[domain.RoleWriter] {
		if entry.Revision != int64(11-i) || entry.AdditionalInstructions != fmt.Sprintf("Saved instruction %d", 10-i) || entry.ActorLabel != "Local administrator" {
			t.Fatal("recent history order, text or actor label changed", entry)
		}
	}
	for i := 0; i < 50; i++ {
		attempts := 2 + i%2
		state.SpeechRetries = &domain.RetryOverrides{MaxAttempts: &attempts}
		save()
	}
	response = secureRequest(t, h, nil, "GET", modelSettingsPath, nil, 200, admin)
	history = readInstructionHistory(t, response.Body.Bytes())
	for role, entries := range history {
		if len(entries) != 0 {
			t.Fatal("oldest snapshot without a predecessor was presented as a prompt edit", role, entries)
		}
	}
}
