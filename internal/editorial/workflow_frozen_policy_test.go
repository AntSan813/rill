package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

// A persisted workflow returns only the result validated against its original
// spec. Reconstructing a different spec during publication must not relabel it.
type frozenPolicyComposer struct {
	spec   *editorial.DialogueSpec
	finish bool
}

func (c *frozenPolicyComposer) FrozenDialogueSpec(context.Context) (*editorial.DialogueSpec, error) {
	return c.spec, nil
}
func (c *frozenPolicyComposer) Compose(_ context.Context, spec editorial.DialogueSpec) (providers.Dialogue, string, error) {
	if !c.finish {
		c.spec = &spec
		return providers.Dialogue{}, "", &editorial.CompositionPending{ID: "frozen-policy"}
	}
	if domain.JSONHash(spec) != domain.JSONHash(*c.spec) {
		return providers.Dialogue{}, "", fmt.Errorf("publication reconstructed a different frozen spec: ceiling %d became %d", c.spec.MaxWords, spec.MaxWords)
	}
	raw, _ := json.Marshal(providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{
		{HostID: c.spec.Channel.Hosts[0].ID, Kind: "fact", Text: "A fictional evaluation reports measured limits.", SourceIDs: []string{c.spec.CitationIDs[0]}},
		{HostID: c.spec.Channel.Hosts[1].ID, Kind: "commentary", Text: "Those limits remain uncertain.", SourceIDs: []string{}},
	}})
	dialogue, err := c.spec.DecodeDialogue(raw, true)
	return dialogue, "model-reviewed", err
}

type frozenPolicyEnvelope struct {
	Length                 *domain.SegmentLength `json:"length"`
	WritingEvidenceVersion string                `json:"writing_evidence_version"`
}

type frozenPolicyInput struct {
	MaxWords int                `json:"max_words"`
	Story    domain.Story       `json:"story"`
	Target   domain.FrameTarget `json:"target"`
}

func freezePolicyFixture(t *testing.T, frame bool) (*store.Store, *editorial.Producer, *frozenPolicyComposer, domain.Source, string) {
	t.Helper()
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source("frozen-writing-policy", "A fictional model evaluation measures developer limits")
	connector := acquireScopedReport(t, db, "", "frozen-writing-policy", topic, report)
	connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Permitted fictional test evidence"}
	connector, err = db.SaveSource(ctx, connector, connector.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	reports := make([]domain.Article, 4)
	for i := range reports {
		reports[i] = report
		reports[i].URL += fmt.Sprint(i)
		reports[i].FullerEvidence = editorialArticleCapture(connector, reports[i], strings.Repeat(string(rune('a'+i))+" ", domain.FullerEvidenceTextLimit/2))
	}
	connections, _ := db.Connections(ctx)
	if _, err = db.ImportSource(ctx, connector, connections, reports, 0, now); err != nil {
		t.Fatal(err)
	}
	channel := p.SnapshotChannel()
	channel.SourceIDs = []string{connector.ID}
	channel, err = db.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	p.Text = &generated{}
	saveLengthPolicy(t, db, "short")
	coverage := ""
	if frame {
		target := approvedFixtureFrame(t, db, channel, "frozen-policy-frame", false, report.PublishedAt)
		coverage = target.Coverage.ID()
	} else {
		coverage = firstLengthCandidate(t, p).CoverageID
	}
	composer := &frozenPolicyComposer{}
	_, err = p.PrepareListening(editorial.WithDialogueComposer(ctx, composer), coverage, "alice", false)
	var pending *editorial.CompositionPending
	if !errors.As(err, &pending) || composer.spec == nil {
		t.Fatal("fixture did not freeze its dialogue", composer.spec, err)
	}
	return db, p, composer, connector, coverage
}

func frozenInputs(t *testing.T, spec *editorial.DialogueSpec, frame bool) (frozenPolicyInput, domain.Article, domain.Article) {
	t.Helper()
	var input, publication frozenPolicyInput
	if err := json.Unmarshal(spec.Input, &input); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(spec.PublicationInput, &publication); err != nil {
		t.Fatal("full publication input was not frozen alongside writer input", err)
	}
	if input.MaxWords != spec.MaxWords || publication.MaxWords != spec.MaxWords {
		t.Fatalf("different frozen writer/publication ceilings: %d, %d, %d", spec.MaxWords, input.MaxWords, publication.MaxWords)
	}
	bounded, full := input.Story.Sources, publication.Story.Sources
	if frame {
		bounded, full = input.Target.Story.Sources, publication.Target.Story.Sources
	}
	for _, report := range full {
		if report.ID == bounded[0].ID {
			return input, bounded[0], report
		}
	}
	t.Fatal("bounded report lost its full publication evidence")
	return input, domain.Article{}, domain.Article{}
}

func TestWorkflowNewPolicyFreezesPublicationEvidenceCeilingAndLength(t *testing.T) {
	for _, frame := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "frame"}[frame], func(t *testing.T) {
			db, p, composer, connector, coverage := freezePolicyFixture(t, frame)
			_, bounded, publication := frozenInputs(t, composer.spec, frame)
			if composer.spec.MaxWords != 180 || bounded.FullerEvidence == nil || publication.FullerEvidence == nil || bounded.FullerEvidence.SourceID != "" || publication.FullerEvidence.SourceID != connector.ID || len(bounded.FullerEvidence.Text) >= len(publication.FullerEvidence.Text) {
				t.Fatal("bounded writer input or full frozen provenance was lost", composer.spec.MaxWords, bounded.FullerEvidence, publication.FullerEvidence)
			}
			var metadata frozenPolicyEnvelope
			raw, _ := json.Marshal(composer.spec)
			if err := json.Unmarshal(raw, &metadata); err != nil || metadata.Length == nil || metadata.Length.WordCeiling != 180 || metadata.Length.Words != 0 || metadata.Length.EvidenceChars <= 0 || metadata.Length.EvidenceChars > 32000 || metadata.WritingEvidenceVersion != editorial.WritingPolicyVersion {
				t.Fatalf("new workflow did not freeze its bounded-evidence length policy: %+v, %v", metadata, err)
			}
			// An administrator can change the default while durable work waits;
			// the already purchased writer/reviewer still use the frozen Short cap.
			saveLengthPolicy(t, db, "normal")
			composer.finish = true
			prepared, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), composer), coverage, "alice", false)
			if err != nil {
				t.Fatal("frozen work could not publish", err)
			}
			want := *metadata.Length
			for _, turn := range prepared.Segment.Turns {
				want.Words += len(strings.Fields(turn.Text))
			}
			if !reflect.DeepEqual(prepared.Segment.Length, &want) || prepared.Segment.WritingEvidenceVersion != metadata.WritingEvidenceVersion {
				t.Fatalf("publication recalculated frozen length/version: got %+v/%q, want %+v/%q", prepared.Segment.Length, prepared.Segment.WritingEvidenceVersion, want, metadata.WritingEvidenceVersion)
			}
			found := false
			for _, report := range prepared.Segment.Sources {
				if report.ID == publication.ID {
					found = true
					if domain.JSONHash(report) != domain.JSONHash(publication) || report.FullerEvidence.Validate() != nil {
						t.Fatal("published evidence no longer matches full frozen evidence", report)
					}
				}
			}
			if !found {
				t.Fatal("published segment dropped frozen source", publication.ID)
			}
		})
	}
}

func TestWorkflowPreRolloutSpecRetainsOriginalCeilingAndPolicyProvenance(t *testing.T) {
	for _, frame := range []bool{false, true} {
		for _, legacy := range []bool{false, true} {
			name := fmt.Sprintf("frame=%t/legacy_capture=%t", frame, legacy)
			t.Run(name, func(t *testing.T) {
				db, p, composer, _, coverage := freezePolicyFixture(t, frame)
				// Model a stored spec from before this policy rollout. JSON editing
				// makes this fixture run against the pre-fix struct as a red test.
				raw, _ := json.Marshal(composer.spec)
				var frozen map[string]json.RawMessage
				_ = json.Unmarshal(raw, &frozen)
				delete(frozen, "length")
				delete(frozen, "writing_evidence_version")
				frozen["max_words"] = json.RawMessage(`90`)
				for _, key := range []string{"input", "publication_input"} {
					var input map[string]json.RawMessage
					_ = json.Unmarshal(frozen[key], &input)
					input["max_words"] = json.RawMessage(`90`)
					frozen[key], _ = json.Marshal(input)
				}
				if legacy {
					delete(frozen, "publication_input")
				}
				raw, _ = json.Marshal(frozen)
				composer.spec = &editorial.DialogueSpec{}
				if err := json.Unmarshal(raw, composer.spec); err != nil {
					t.Fatal(err)
				}
				saveLengthPolicy(t, db, "normal")
				composer.finish = true
				prepared, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), composer), coverage, "alice", false)
				if err != nil {
					t.Fatal("pre-rollout spec could not publish under its original ceiling", err)
				}
				if prepared.Segment.Length != nil || prepared.Segment.WritingEvidenceVersion != "" {
					t.Fatalf("pre-rollout result received newly calculated policy claims: %+v, %q", prepared.Segment.Length, prepared.Segment.WritingEvidenceVersion)
				}
				captures := 0
				for _, report := range prepared.Segment.Sources {
					if capture := report.FullerEvidence; capture != nil {
						captures++
						if capture.SourceID == "" || capture.Validate() != nil {
							t.Fatal("legacy policy publication lost its verified capture provenance", capture)
						}
					}
				}
				if captures != 4 {
					t.Fatal("legacy policy publication dropped captured evidence", captures)
				}
			})
		}
	}
}

func TestWorkflowPreRolloutPublicationCannotOccupyCurrentPolicyCache(t *testing.T) {
	for _, frame := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "frame"}[frame], func(t *testing.T) {
			db, p, old, _, coverage := freezePolicyFixture(t, frame)
			raw, _ := json.Marshal(old.spec)
			var frozen map[string]json.RawMessage
			_ = json.Unmarshal(raw, &frozen)
			delete(frozen, "length")
			delete(frozen, "writing_evidence_version")
			raw, _ = json.Marshal(frozen)
			old.spec = &editorial.DialogueSpec{}
			if err := json.Unmarshal(raw, old.spec); err != nil {
				t.Fatal(err)
			}
			old.finish = true
			legacy, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), old), coverage, "alice", false)
			if err != nil {
				t.Fatal("pre-rollout work could not finish", err)
			}
			immutable := domain.JSONHash(legacy.Segment)
			p.Now = func() time.Time { return now.Add(time.Minute) }
			current := &frozenPolicyComposer{}
			_, err = p.PrepareListening(editorial.WithDialogueComposer(context.Background(), current), coverage, "alice", false)
			var pending *editorial.CompositionPending
			if !errors.As(err, &pending) || current.spec == nil {
				t.Fatal("legacy frozen output occupied the current writing-policy cache", legacy.Segment.ID, err)
			}
			var metadata frozenPolicyEnvelope
			raw, _ = json.Marshal(current.spec)
			if json.Unmarshal(raw, &metadata) != nil || metadata.Length == nil || metadata.WritingEvidenceVersion != editorial.WritingPolicyVersion {
				t.Fatal("replacement did not freeze the current policy", string(raw))
			}
			current.finish = true
			replacement, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), current), coverage, "alice", false)
			if err != nil || replacement.Segment.ID == legacy.Segment.ID || replacement.Segment.WritingEvidenceVersion != editorial.WritingPolicyVersion || replacement.Candidate.CoverageID != legacy.Candidate.CoverageID {
				t.Fatal("current replacement did not retain coverage and separate publication identity", replacement, err)
			}
			saved, err := db.Segment(context.Background(), legacy.Segment.ID)
			if err != nil || domain.JSONHash(saved) != immutable {
				t.Fatal("replacement mutated historical dialogue", saved, err)
			}
		})
	}
}

func TestWorkflowLatePreRolloutReceiptKeepsReadyCurrentPublication(t *testing.T) {
	db, p, old, _, coverage := freezePolicyFixture(t, false)
	raw, _ := json.Marshal(old.spec)
	var frozen map[string]json.RawMessage
	_ = json.Unmarshal(raw, &frozen)
	delete(frozen, "length")
	delete(frozen, "writing_evidence_version")
	raw, _ = json.Marshal(frozen)
	old.spec = &editorial.DialogueSpec{}
	if err := json.Unmarshal(raw, old.spec); err != nil {
		t.Fatal(err)
	}
	current := &frozenPolicyComposer{}
	_, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), current), coverage, "alice", false)
	var pending *editorial.CompositionPending
	if !errors.As(err, &pending) || current.spec == nil {
		t.Fatal("current replacement did not freeze", err)
	}
	current.finish = true
	ready, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), current), coverage, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	old.finish = true
	p.Now = func() time.Time { return now.Add(time.Minute) }
	late, err := p.PrepareListening(editorial.WithDialogueComposer(context.Background(), old), coverage, "alice", false)
	if err != nil || late.Segment.ID != ready.Segment.ID || late.Segment.WritingEvidenceVersion != editorial.WritingPolicyVersion {
		t.Fatal("late old receipt replaced an already ready current publication", late, ready, err)
	}
	latest, err := db.LastPublishedSegment(context.Background(), ready.Segment.StoryID, p.SnapshotChannel().ID)
	if err != nil || latest.ID != ready.Segment.ID {
		t.Fatal("late old receipt replaced current station availability", latest, err)
	}
}
