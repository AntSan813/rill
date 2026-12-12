package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type lengthSettingsStore struct {
	ProducerStore
	settings domain.DeveloperSettings
	err      error
	reads    int
}

func (s *lengthSettingsStore) DeveloperSettings(context.Context) (domain.DeveloperSettings, error) {
	s.reads++
	return s.settings, s.err
}

func lengthPolicyContext(t *testing.T, p *Producer, policy string) context.Context {
	t.Helper()
	settings := domain.DefaultDeveloperSettings()
	settings.StoryLength = policy
	p.Store = &lengthSettingsStore{settings: settings}
	ctx, err := p.PinDeveloperSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestDeveloperLengthPinsSettingsForOneJob(t *testing.T) {
	p := &Producer{Text: providers.Preview{}}
	ctx := lengthPolicyContext(t, p, "short")
	reader := p.Store.(*lengthSettingsStore)
	old := p.LengthFingerprint(ctx)
	reader.settings.StoryLength = "normal"
	again, err := p.PinDeveloperSettings(ctx)
	if err != nil || p.LengthFingerprint(again) != old || reader.reads != 1 || p.LengthFingerprint(context.Background()) != "" {
		t.Fatal("in-flight cap changed or a new job missed the saved cap", reader.reads, err)
	}
}

func TestDeveloperLengthReadFailureStopsBeforeWriting(t *testing.T) {
	want := errors.New("fixture settings unavailable")
	writer := &formatWriter{format: domain.FormatDiscussion, host: "jules"}
	p := &Producer{Text: writer, Store: &lengthSettingsStore{err: want}}
	_, err := p.write(context.Background(), providers.Brief{Channel: domain.DefaultChannel()}, "fixture", time.Now())
	if !errors.Is(err, want) || len(writer.requests) != 0 {
		t.Fatal("settings failure dispatched unbounded writing", err, len(writer.requests))
	}
}

func TestDeveloperLengthCreatorRequestRespectsBriefCap(t *testing.T) {
	writer := &formatWriter{format: domain.FormatDiscussion, host: "jules"}
	p := &Producer{Text: writer}
	ctx := lengthPolicyContext(t, p, "short")
	station := domain.DefaultChannel()
	policy := station.CurationSettings()
	policy.PreferredDepth = "deep"
	station.Curation = &policy
	document := domain.StoryDocument{ID: "document", Revision: 1, Content: domain.StoryDocumentContent{Title: "A fictional authored explanation", Markdown: evidenceWords(400)}}
	content, err := p.GenerateCreatorDocument(ctx, station, document)
	if err != nil {
		t.Fatal(err)
	}
	if content.GeneratedLength == nil || content.GeneratedLength.WordCeiling != 180 || content.GeneratedLength.Depth != "brief" || content.GeneratedLength.Cap != "developer" || content.GeneratedLength.EvidenceChars != utf8.RuneCountInString(document.Content.Markdown)-1 || content.GeneratedLength.Words != 10 {
		t.Fatalf("authored generation lost its server-side decision: %+v", content.GeneratedLength)
	}
	for _, request := range writer.requests {
		if request.Task == "dialogue" && !strings.Contains(request.Instructions, "Station depth: Brief:") || strings.Contains(request.Instructions, "Station depth: Deep:") || request.Task == "editorial_review" && strings.Contains(request.Instructions, "Station depth: Brief:") {
			t.Fatal("authored request ignored developer depth", request.Instructions)
		}
	}
	raw, _ := json.Marshal(writer.requests[0].Input)
	var input struct {
		MaxWords int            `json:"max_words"`
		Channel  domain.Channel `json:"channel"`
	}
	if err := json.Unmarshal(raw, &input); err != nil || input.MaxWords != 180 || input.Channel.CurationSettings().PreferredDepth != "brief" {
		t.Fatal("authored request ignored the hard cap", string(raw), err)
	}
}
