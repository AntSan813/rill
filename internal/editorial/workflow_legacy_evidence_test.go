package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type legacyEvidenceComposer struct {
	spec   *editorial.DialogueSpec
	finish bool
}

func (c *legacyEvidenceComposer) FrozenDialogueSpec(context.Context) (*editorial.DialogueSpec, error) {
	return c.spec, nil
}

func (c *legacyEvidenceComposer) Compose(ctx context.Context, spec editorial.DialogueSpec) (providers.Dialogue, string, error) {
	if !c.finish {
		c.spec = &spec
		return providers.Dialogue{}, "", &editorial.CompositionPending{ID: "legacy-dialogue"}
	}
	var brief providers.Brief
	if err := json.Unmarshal(c.spec.Input, &brief); err != nil {
		return providers.Dialogue{}, "", err
	}
	raw, err := (providers.Preview{}).GenerateJSON(ctx, providers.JSONRequest{Task: "dialogue", Input: brief})
	var dialogue providers.Dialogue
	if err == nil {
		err = json.Unmarshal(raw, &dialogue)
	}
	return dialogue, "model-reviewed", err
}

func legacyEvidenceFixture(t *testing.T) (*store.Store, *editorial.Producer, domain.Source, *legacyEvidenceComposer, string) {
	t.Helper()
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source("legacy-workflow-capture", "Atlas releases an open language model for developers")
	connector := acquireScopedReport(t, db, "", "legacy-workflow-capture", topic, report)
	connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Permitted fixture article"}
	connector, err = db.SaveSource(ctx, connector, connector.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	report.FullerEvidence = editorialArticleCapture(connector, report, strings.Repeat("Frozen fictional evaluation detail. ", 100))
	if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	channel := p.SnapshotChannel()
	channel.SourceIDs = []string{connector.ID}
	p.SetChannel(channel)
	p.Text = &generated{}
	pool, err := p.ListeningPool(ctx, "listener", false, now)
	if err != nil || len(pool) != 1 {
		t.Fatal("missing captured story", pool, err)
	}
	composer := &legacyEvidenceComposer{}
	_, err = p.PrepareListening(editorial.WithDialogueComposer(ctx, composer), pool[0].CoverageID, "listener", false)
	var pending *editorial.CompositionPending
	if !errors.As(err, &pending) || composer.spec == nil || len(composer.spec.PublicationInput) == 0 {
		t.Fatal("fixture did not freeze private editorial work", composer.spec, err)
	}
	// Production receipts written before publication_input froze only this
	// bounded model input, deliberately omitting connector provenance.
	composer.spec.PublicationInput = nil
	return db, p, connector, composer, pool[0].CoverageID
}

func TestWorkflowLegacyFullerEvidenceResumesFrozenPreparation(t *testing.T) {
	for _, bounded := range []bool{false, true} {
		name := "complete_capture"
		if bounded {
			name = "bounded_capture"
		}
		t.Run(name, func(t *testing.T) {
			_, p, connector, composer, coverage := legacyEvidenceFixture(t)
			var brief providers.Brief
			if err := json.Unmarshal(composer.spec.Input, &brief); err != nil {
				t.Fatal(err)
			}
			capture := brief.Story.Sources[0].FullerEvidence
			if capture == nil || capture.SourceID != "" || capture.PolicySHA256 != "" {
				t.Fatal("legacy fixture unexpectedly retained provenance", capture)
			}
			if bounded {
				capture.Text = capture.Text[:400]
				capture.Truncated = true
				composer.spec.Input, _ = json.Marshal(brief)
			}
			frozen := string(composer.spec.Input)
			ctx := context.Background()
			if err := p.CheckWorkflowDialogueEvidence(ctx, *composer.spec); err != nil {
				t.Fatal("unchanged permitted legacy capture could not resume", err)
			}
			composer.finish = true
			prepared, err := p.PrepareListening(editorial.WithDialogueComposer(ctx, composer), coverage, "listener", false)
			if err != nil {
				t.Fatal("legacy dialogue could not reach publication", err)
			}
			published := prepared.Segment.Sources[0].FullerEvidence
			if published == nil || published.SourceID != connector.ID || published.Text != capture.Text || published.Truncated != capture.Truncated {
				t.Fatal("publication changed frozen text or lost verified provenance", published)
			}
			if err = published.Validate(); err != nil || string(composer.spec.Input) != frozen {
				t.Fatal("legacy recovery mutated model input or made invalid capture evidence", err)
			}
		})
	}
}

func TestWorkflowLegacyFullerEvidenceStillChecksCurrentScopeAndFrozenContent(t *testing.T) {
	for _, scenario := range []string{"source_deselected", "capture_origin_deselected", "policy_changed", "capture_text_changed", "excerpt_changed", "report_scope_changed"} {
		t.Run(scenario, func(t *testing.T) {
			db, p, connector, composer, _ := legacyEvidenceFixture(t)
			ctx := context.Background()
			var brief providers.Brief
			_ = json.Unmarshal(composer.spec.Input, &brief)
			switch scenario {
			case "source_deselected":
				channel := p.SnapshotChannel()
				channel.SourceIDs = []string{}
				p.SetChannel(channel)
			case "capture_origin_deselected":
				topics, _ := db.Topics(ctx)
				report := brief.Story.Sources[0]
				report.FullerEvidence = nil
				second := acquireScopedReport(t, db, "", "same-report-other-origin", topics[0], report)
				channel := p.SnapshotChannel()
				channel.SourceIDs = []string{second.ID}
				p.SetChannel(channel)
			case "policy_changed":
				connector.FullerEvidence.PermissionNote = "A different acquisition policy"
				if _, err := db.SaveSource(ctx, connector, connector.Version, now.Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
			case "capture_text_changed":
				brief.Story.Sources[0].FullerEvidence.Text = "Unrecorded replacement evidence."
			case "excerpt_changed":
				brief.Story.Sources[0].Excerpt = "An unsupported replacement excerpt."
			case "report_scope_changed":
				brief.Story.Sources[0].AcquisitionScope = "another-owner"
			}
			composer.spec.Input, _ = json.Marshal(brief)
			if err := p.CheckWorkflowDialogueEvidence(ctx, *composer.spec); !errors.Is(err, editorial.ErrListeningSelectionChanged) {
				t.Fatal("legacy recovery authorized changed evidence or scope", err)
			}
		})
	}
}

func TestWorkflowLegacyFullerEvidenceUsesItsHistoricalReportVersion(t *testing.T) {
	db, p, connector, composer, _ := legacyEvidenceFixture(t)
	ctx := context.Background()
	var brief providers.Brief
	_ = json.Unmarshal(composer.spec.Input, &brief)
	report := brief.Story.Sources[0]
	report.Excerpt = "A later fictional update changes the evaluation and license."
	report.FullerEvidence = editorialArticleCapture(connector, report, "Later reporting must not replace the frozen capture.")
	report.FullerEvidence.CheckedAt, report.FullerEvidence.AcquiredAt = now.Add(time.Minute), now.Add(time.Minute)
	connections, _ := db.Connections(ctx)
	if _, err := db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := p.CheckWorkflowDialogueEvidence(ctx, *composer.spec); err != nil {
		t.Fatal("still-authorized historical captured reporting was replaced by live content", err)
	}
}

func TestWorkflowLegacyFullerEvidenceChecksRelatedAndFrameHistory(t *testing.T) {
	for _, scenario := range []string{"related_news", "frame_history"} {
		t.Run(scenario, func(t *testing.T) {
			_, p, _, composer, _ := legacyEvidenceFixture(t)
			var brief providers.Brief
			if err := json.Unmarshal(composer.spec.Input, &brief); err != nil {
				t.Fatal(err)
			}
			contextStory := brief.Story
			contextStory.Sources = append([]domain.Article{}, brief.Story.Sources...)
			capture := *contextStory.Sources[0].FullerEvidence
			contextStory.Sources[0].FullerEvidence = &capture
			freeze := func() {
				if scenario == "related_news" {
					brief.Memories = []domain.Memory{{StoryID: contextStory.ID, AcquisitionScope: contextStory.AcquisitionScope, Sources: contextStory.Sources}}
					composer.spec.Input, _ = json.Marshal(brief)
				} else {
					composer.spec.Input, _ = json.Marshal(map[string]any{"target": domain.FrameTarget{Story: brief.Story}, "history": []domain.FrameTarget{{Story: contextStory}}})
				}
			}
			freeze()
			if err := p.CheckWorkflowDialogueEvidence(context.Background(), *composer.spec); err != nil {
				t.Fatal("permitted legacy context could not resume", err)
			}
			capture.Text = "Unrecorded context cannot acquire another capture's provenance."
			freeze()
			if err := p.CheckWorkflowDialogueEvidence(context.Background(), *composer.spec); !errors.Is(err, editorial.ErrListeningSelectionChanged) {
				t.Fatal("changed legacy context bypassed provenance verification", err)
			}
		})
	}
}
