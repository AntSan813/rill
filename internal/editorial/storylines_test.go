package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"fmt"
	"testing"
	"time"
)

type storylineWriter struct {
	calls   int
	history []domain.FrameTarget
}

func (*storylineWriter) Info() providers.Info {
	return providers.Info{Name: "fictional-storyline-fixture", Mode: "generated", Model: "fixture"}
}
func (w *storylineWriter) GenerateJSON(ctx context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	if r.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	if r.Task != "dialogue" {
		return nil, fmt.Errorf("unexpected task %s", r.Task)
	}
	raw, _ := json.Marshal(r.Input)
	var input struct {
		Channel     domain.Channel          `json:"channel"`
		Target      domain.FrameTarget      `json:"target"`
		Explanation domain.FrameExplanation `json:"explanation"`
		History     []domain.FrameTarget    `json:"history"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	w.history = input.History
	return json.Marshal(providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{{HostID: input.Channel.Hosts[0].ID, Kind: "fact", Text: input.Explanation.Kind + ": " + input.Target.Story.Title, SourceIDs: []string{input.Target.Story.Sources[0].ID}}, {HostID: input.Channel.Hosts[1].ID, Kind: "commentary", Text: "Fictional mechanics fixture; no editorial quality claim.", SourceIDs: []string{}}}})
}
func approvedFixtureFrame(t *testing.T, db *store.Store, station domain.Channel, id string, material bool, at time.Time, reportURLs ...string) domain.FrameTarget {
	t.Helper()
	stories, err := db.StoriesForChannel(context.Background(), station)
	if err != nil {
		t.Fatal(err)
	}
	target := domain.FrameTarget{Frame: domain.StoryFrame{ID: id, StationID: station.ID, Question: "How do the two fictional controls compare?"}, PromisedPoints: []string{"Fictional current controls and uncertainty"}, OrientationPoints: []string{"Fictional original misuse question"}, Story: domain.Story{Title: "Fictional comparison", Labels: []string{"AI"}, LatestPublishedAt: at}}
	for _, story := range stories {
		if !domain.SharedReporting(story) {
			continue
		}
		m := domain.FrameMember{StoryID: story.ID, Development: story.Development(), EvidenceRevision: story.Version, Relationship: "fixture-approved comparable control evidence"}
		for _, report := range story.Sources {
			if len(reportURLs) > 0 {
				matched := false
				for _, url := range reportURLs {
					matched = matched || report.URL == url
				}
				if !matched {
					continue
				}
			}
			m.ReportIDs = append(m.ReportIDs, report.ID)
			target.Story.Sources = append(target.Story.Sources, report)
		}
		if len(m.ReportIDs) > 0 {
			target.Frame.Members = append(target.Frame.Members, m)
		}
	}
	target.EvidenceHash = domain.JSONHash(target.Story.Sources)
	target, err = db.ApproveFrameTarget(context.Background(), target, material, station.SettingsVersion, "alice", false, at)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestStorylineCachedVariantRechecksHistoricalPermissions(t *testing.T) {
	for _, kind := range []string{domain.ExplanationFull, domain.ExplanationFollowUp} {
		for _, revoke := range []string{"source", "capture"} {
			t.Run(kind+"/"+revoke, func(t *testing.T) {
				ctx := context.Background()
				db, p := setup(t)
				topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
				if err != nil {
					t.Fatal(err)
				}
				main := source("cached-primary", "Fictional AI control evaluation")
				primary := acquireScopedReport(t, db, "", "cached-primary", topic, main)
				historical := source("cached-history", "A distinct fictional related control")
				secondary := acquireScopedReport(t, db, "", "cached-history", topic, historical)
				connections, err := db.Connections(ctx)
				if err != nil {
					t.Fatal(err)
				}
				importReport := func(connector domain.Source, report domain.Article) {
					t.Helper()
					selected := []domain.Connection{}
					for _, connection := range connections {
						if connection.SourceID == connector.ID {
							selected = append(selected, connection)
						}
					}
					if _, err := db.ImportSource(ctx, connector, selected, []domain.Article{report}, 0, now); err != nil {
						t.Fatal(err)
					}
				}
				if revoke == "capture" {
					secondary.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted evidence"}
					secondary, err = db.SaveSource(ctx, secondary, secondary.Version, now)
					if err != nil {
						t.Fatal(err)
					}
					historical.FullerEvidence = editorialArticleCapture(secondary, historical, "Frozen fictional historical control details.")
					importReport(secondary, historical)
				}
				station := p.SnapshotChannel()
				writer := &storylineWriter{}
				p.Text = writer
				frameID, actor := "cached-context-frame", "bob"
				var baseline domain.FrameTarget
				if kind == domain.ExplanationFollowUp {
					actor = "alice"
					baseline = approvedFixtureFrame(t, db, station, frameID, false, main.PublishedAt, main.URL)
					first, err := p.PrepareListening(ctx, baseline.Coverage.ID(), actor, false)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = db.CompletePublication(ctx, actor, actor, false, domain.ExactCompletion{CompletionID: "cached-baseline", StationID: station.ID, PublicationID: first.Candidate.PublicationID, SegmentID: first.Segment.ID, Coverage: baseline.Coverage}, now); err != nil {
						t.Fatal(err)
					}
					main.Excerpt = "An independently measured fictional bypass begins a new restriction."
					main.PublishedAt = now.Add(-2 * time.Minute)
					importReport(primary, main)
				}
				prior := approvedFixtureFrame(t, db, station, frameID, kind == domain.ExplanationFollowUp, main.PublishedAt)
				main.Excerpt = "The fictional restriction produces a new measured outcome."
				main.PublishedAt = now.Add(-time.Minute)
				importReport(primary, main)
				target := approvedFixtureFrame(t, db, station, frameID, true, main.PublishedAt, main.URL)
				prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), actor, false)
				if err != nil || prepared.Candidate.ExplanationKind != kind {
					t.Fatalf("initial %s variant: %v", kind, err)
				}
				variant, err := db.FrameVariantForSegment(ctx, prepared.Segment.ID)
				if err != nil || len(variant.ContextTargetIDs) == 0 || variant.ContextTargetIDs[len(variant.ContextTargetIDs)-1] != prior.ID() || len(prepared.Segment.Memories) != 1 {
					t.Fatal("fixture did not retain the historical target", err)
				}
				candidate := func() editorial.ListeningCandidate {
					t.Helper()
					heard, err := db.HeardCoverage(ctx, actor, station.ID)
					if err != nil {
						t.Fatal(err)
					}
					pool, err := p.ListeningPoolWithHistory(ctx, actor, false, now, heard)
					if err != nil {
						t.Fatal(err)
					}
					for _, value := range pool {
						if value.CoverageID == target.Coverage.ID() {
							return value
						}
					}
					t.Fatal("current target became ineligible")
					return editorial.ListeningCandidate{}
				}
				if value := candidate(); !value.ScriptReady || value.SegmentID != prepared.Segment.ID {
					t.Fatal("permitted historical variant was not reusable")
				}
				if revoke == "source" {
					secondary.Enabled = false
				} else {
					secondary.FullerEvidence.Enabled = false
				}
				if _, err = db.SaveSource(ctx, secondary, secondary.Version, now); err != nil {
					t.Fatal(err)
				}
				calls := writer.calls
				value := candidate()
				if value.ScriptReady || value.SegmentID != "" || value.PublicationID != "" || value.PreparationID == prepared.Candidate.PreparationID || value.ExplanationKind != kind || writer.calls != calls {
					t.Fatalf("revoked historical %s still ready or changed explanation: %+v", revoke, value)
				}
				replacement, err := p.PrepareListening(ctx, target.Coverage.ID(), actor, false)
				if err != nil || replacement.Segment.ID == prepared.Segment.ID || writer.calls != calls+2 || replacement.Candidate.Coverage != target.Coverage || !replacement.Candidate.FirstEligibleAt.Equal(target.FirstEligibleAt) {
					t.Fatalf("scoped replacement failed or changed target/age: %v, calls=%d", err, writer.calls-calls)
				}
				retained, err := db.FrameVariantForSegment(ctx, replacement.Segment.ID)
				if err != nil {
					t.Fatal(err)
				}
				if kind == domain.ExplanationFull {
					if len(retained.ContextTargetIDs) != 0 || len(replacement.Segment.Memories) != 0 {
						t.Fatal("FULL retained the revoked historical target")
					}
				} else if len(retained.ContextTargetIDs) != 1 || retained.ContextTargetIDs[0] != baseline.ID() || len(replacement.Segment.Memories) != 1 || domain.JSONHash(replacement.Segment.Memories[0].Sources) != domain.JSONHash(baseline.Story.Sources) {
					t.Fatal("follow-up failed to retain only its permitted baseline")
				}
				for _, report := range replacement.Segment.Sources {
					if report.URL == historical.URL {
						t.Fatal("replacement kept a revoked historical citation")
					}
				}
				for range 2 {
					value := candidate()
					again, err := p.PrepareListening(ctx, target.Coverage.ID(), actor, false)
					if err != nil || !value.ScriptReady || value.SegmentID != replacement.Segment.ID || again.Segment.ID != replacement.Segment.ID || writer.calls != calls+2 {
						t.Fatalf("replacement retry repurchased unchanged work: %v, calls=%d", err, writer.calls-calls)
					}
				}
				oldSegment, err := db.Segment(ctx, prepared.Segment.ID)
				if err != nil || domain.JSONHash(oldSegment) != domain.JSONHash(prepared.Segment) {
					t.Fatal("historical transcript was changed", err)
				}
				oldShow, err := db.Show(ctx, prepared.Show.ID)
				if err != nil || domain.JSONHash(oldShow) != domain.JSONHash(prepared.Show) {
					t.Fatal("historical publication was changed", err)
				}
			})
		}
	}
}

type failedFramePublicationStore struct {
	*store.Store
	fail bool
}

func (s *failedFramePublicationStore) SaveFrameVariant(ctx context.Context, variant domain.FrameVariant, show domain.Show, segments []domain.Segment, version int, actor string, admin bool) error {
	if s.fail {
		return errors.New("fixture frame publication failure")
	}
	return s.Store.SaveFrameVariant(ctx, variant, show, segments, version, actor, admin)
}

func TestStorylineReviewedScriptSurvivesPublicationFailure(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	writer := &storylineWriter{}
	p.Text = writer
	importAll(t, db, source("retained-frame-script", "Fictional AI control evaluation"))
	target := approvedFixtureFrame(t, db, p.SnapshotChannel(), "retained-frame", false, now)
	publication := &failedFramePublicationStore{Store: db, fail: true}
	p.Store = publication
	if _, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false); err == nil || writer.calls != 2 {
		t.Fatalf("expected publication failure after writing/review: %v, calls=%d", err, writer.calls)
	}
	pool, err := p.ListeningPool(ctx, "alice", false, now)
	if err != nil || len(pool) != 1 || pool[0].ScriptReady {
		t.Fatal("failed publication became ready", err)
	}
	cached, err := db.CachedSegment(ctx, pool[0].PreparationID)
	if err != nil || cached.Review != "model-reviewed" {
		t.Fatal("reviewed script was not retained privately", err)
	}
	if _, err = db.Segment(ctx, cached.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("private script became listener-readable", err)
	}
	if _, err = db.FrameVariant(ctx, pool[0].PreparationID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("failed publication saved a variant", err)
	}
	publication.fail = false
	for range 2 {
		prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
		if err != nil || writer.calls != 2 || domain.JSONHash(prepared.Segment) != domain.JSONHash(cached) || prepared.Candidate.PreparationID != pool[0].PreparationID {
			t.Fatalf("retry repurchased or replaced the reviewed script: %v, calls=%d", err, writer.calls)
		}
	}
}
func TestStorylineRuntimeFullFollowUpSameTargetAndRetainedHistory(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	station := p.SnapshotChannel()
	writer := &storylineWriter{}
	p.Text = writer
	a := source("controls-a", "Atlas model misuse control details")
	b := source("controls-b", "Boreal explains independent security defense")
	importAll(t, db, a, b)
	d1 := approvedFixtureFrame(t, db, station, "fictional-frame", false, now.Add(-time.Hour))
	pool, err := p.ListeningPool(ctx, "alice", false, now)
	if err != nil || len(pool) != 1 || pool[0].Coverage != d1.Coverage {
		t.Fatalf("frame eligibility %+v %v", pool, err)
	}
	first, err := p.PrepareListening(ctx, d1.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	association, err := db.StationCoverage(ctx, station.ID, first.Segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := db.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "heard-d1", StationID: station.ID, PublicationID: association.PublicationID, SegmentID: association.SegmentID, Coverage: association.Coverage}, now)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.Coverage.StoryID != d1.Frame.ID {
		t.Fatal("member event gained heard coverage")
	}
	corroboration := a
	corroboration.URL = "https://example.com/corroboration"
	corroboration.PublishedAt = now.Add(-30 * time.Minute)
	importAll(t, db, corroboration)
	unchanged := approvedFixtureFrame(t, db, station, d1.Frame.ID, false, now)
	if unchanged.Coverage != d1.Coverage || !unchanged.FirstEligibleAt.Equal(d1.FirstEligibleAt) {
		t.Fatal("corroboration advanced target or reporting age")
	}
	callsBefore := writer.calls
	unheard, err := p.PrepareListening(ctx, d1.Coverage.ID(), "bob", false)
	if err != nil || writer.calls != callsBefore || unheard.Segment.ID != first.Segment.ID {
		t.Fatalf("corroboration rewrote complete unheard explanation: %v", err)
	}

	a.Excerpt = "The fictional control now limits access after researchers demonstrated an independently reported bypass."
	a.PublishedAt = now.Add(-time.Minute)
	importAll(t, db, a)
	d2 := approvedFixtureFrame(t, db, station, d1.Frame.ID, true, now)
	if d2.Sequence != 2 {
		t.Fatalf("target depended on publication order: %+v", d2)
	}
	heard, _ := db.HeardCoverage(ctx, "alice", station.ID)
	alicePool, err := p.ListeningPoolWithHistory(ctx, "alice", false, now, heard)
	if err != nil || len(alicePool) != 1 || alicePool[0].ExplanationKind != domain.ExplanationFollowUp {
		t.Fatalf("returning %+v %v", alicePool, err)
	}
	bobPool, err := p.ListeningPoolWithHistory(ctx, "bob", false, now, nil)
	if err != nil || bobPool[0].ExplanationKind != domain.ExplanationFull || bobPool[0].CoverageID != alicePool[0].CoverageID || bobPool[0].PreparationID == alicePool[0].PreparationID {
		t.Fatalf("unheard %+v %v", bobPool, err)
	}
	// Publish follow-up FIRST; the full variant must retain the approved target.
	follow, err := p.PrepareListening(ctx, d2.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	full, err := p.PrepareListening(ctx, d2.Coverage.ID(), "bob", false)
	if err != nil {
		t.Fatal(err)
	}
	if follow.Candidate.Coverage != full.Candidate.Coverage || follow.Segment.ID == full.Segment.ID || follow.Candidate.ExplanationKind != domain.ExplanationFollowUp || full.Candidate.ExplanationKind != domain.ExplanationFull {
		t.Fatal("variants changed current target or shared transcript identity")
	}
	before := writer.calls
	if _, err = p.PrepareListening(ctx, d2.Coverage.ID(), "alice", false); err != nil || writer.calls != before {
		t.Fatal("shared variant failed cache reuse")
	}
	// An unheard listener cannot manufacture an accepted follow-up occurrence.
	followCoverage, _ := db.StationCoverage(ctx, station.ID, follow.Segment.ID)
	_, err = db.CompletePublication(ctx, "bob", "bob", false, domain.ExactCompletion{CompletionID: "forged-follow", StationID: station.ID, PublicationID: followCoverage.PublicationID, SegmentID: followCoverage.SegmentID, Coverage: followCoverage.Coverage}, now)
	if !errors.Is(err, store.ErrCompletionInvalid) {
		t.Fatalf("unproved follow-up accepted: %v", err)
	}
	pinned, err := db.CoveragePublication(ctx, station.ID, first.Candidate.PublicationID)
	if err != nil || pinned.Coverage != d1.Coverage {
		t.Fatal("later evidence repinned active/historical publication")
	}
	targets, _ := db.FrameTargets(ctx, station.ID)
	if len(targets) != 1 || targets[0].Sequence != 2 {
		t.Fatal("variant publication advanced authority")
	}
	facts, _ := db.CompletionFacts(ctx, "alice")
	if len(facts) != 1 {
		t.Fatal("composite completion fanned out to members")
	}
}

type frameAssessmentFixture struct {
	calls     int
	decision  json.RawMessage
	uncertain bool
}

func (*frameAssessmentFixture) Info() providers.Info {
	return providers.Info{Name: "fictional-frame-assessment", Mode: "generated", Model: "fixture"}
}
func (w *frameAssessmentFixture) GenerateJSON(_ context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	if r.Task == "story_frame_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	if r.Task != "story_frame" {
		return nil, fmt.Errorf("unexpected task %s", r.Task)
	}
	if w.uncertain {
		return json.RawMessage(`{"group":false}`), nil
	}
	return w.decision, nil
}
func TestStorylineAutomaticAssessmentConservativeGroupingAndFailureReceipt(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	a := source("control-a", "Atlas specified model misuse safeguards")
	b := source("control-b", "Boreal publishes distinct enforcement measures")
	price := source("price", "Atlas announces unrelated pricing changes")
	importAll(t, db, a, b, price)
	stories, _ := db.Stories(ctx)
	var first, second, pricing domain.Story
	for _, story := range stories {
		switch story.Title {
		case a.Title:
			first = story
		case b.Title:
			second = story
		case price.Title:
			pricing = story
		}
	}
	if first.ID == "" || second.ID == "" || pricing.ID == "" {
		t.Fatal("fixture did not retain event identities")
	}
	decision, _ := json.Marshal(map[string]any{"group": true, "frame_id": "", "question": "Which specified misuse controls differ?", "title": "Fictional safeguard comparison", "promised_points": []string{"Attributed controls and unknowns"}, "orientation_points": []string{"Bounded misuse question"}, "material": false, "members": []map[string]any{{"story_id": first.ID, "relationship": "explicit comparable control", "report_ids": []string{first.Sources[0].ID}}, {"story_id": second.ID, "relationship": "explicit comparable control", "report_ids": []string{second.Sources[0].ID}}}})
	writer := &frameAssessmentFixture{decision: decision}
	p.Text = writer
	changed, err := p.AssessStoryline(ctx, first.ID, "alice", false)
	if err != nil || !changed || writer.calls != 2 {
		t.Fatalf("automatic assessment %v %v calls=%d", changed, err, writer.calls)
	}
	targets, _ := db.FrameTargets(ctx, p.SnapshotChannel().ID)
	if len(targets) != 1 || len(targets[0].Frame.Members) != 2 || len(targets[0].Frame.Members[0].ReportRevisions) != 1 {
		t.Fatal("exact event/report provenance was not frozen")
	}
	pool, err := p.ListeningPool(ctx, "alice", false, now)
	if err != nil || len(pool) != 2 {
		t.Fatalf("comparison plus unrelated pricing %+v %v", pool, err)
	}
	pricingKept := false
	for _, candidate := range pool {
		pricingKept = pricingKept || candidate.StoryID == pricing.ID
	}
	if !pricingKept {
		t.Fatal("company overlap hid unrelated pricing development")
	}
	changed, err = p.AssessStoryline(ctx, first.ID, "alice", false)
	if err != nil || changed || writer.calls != 2 {
		t.Fatal("repeated preparation repurchased exact relationship assessment")
	}
	writer.uncertain = true
	changed, err = p.AssessStoryline(ctx, pricing.ID, "alice", false)
	if err != nil || changed || writer.calls != 3 {
		t.Fatal("uncertain relationship did not stay separate")
	}
	if changed, err = p.AssessStoryline(ctx, pricing.ID, "alice", false); err != nil || changed || writer.calls != 3 {
		t.Fatal("uncertain assessment was not retained")
	}
}

func TestStorylineSingleEventUsesNewFrameBeforeContextualFollowUp(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	report := source("single-trajectory", "Fictional AI control begins a bounded evaluation")
	importAll(t, db, report)
	stories, _ := db.Stories(ctx)
	event := stories[0]
	decision := func(frameID string, material bool) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"group": true, "frame_id": frameID, "question": "Does the fictional control prevent the measured misuse?", "title": "Fictional ongoing evaluation", "promised_points": []string{"Current attributed evaluation and uncertainty"}, "orientation_points": []string{"Original measured misuse question"}, "material": material, "members": []map[string]any{{"story_id": event.ID, "relationship": "evidence-supported ongoing evaluation", "report_ids": []string{event.Sources[0].ID}}}})
		return raw
	}
	assessment := &frameAssessmentFixture{decision: decision("", false)}
	p.Text = assessment
	if changed, err := p.AssessStoryline(ctx, event.ID, "alice", false); err != nil || !changed {
		t.Fatalf("single-event assessment: %v %v", changed, err)
	}
	targets, _ := db.FrameTargets(ctx, p.SnapshotChannel().ID)
	d1 := targets[0]
	if len(d1.Frame.Members) != 1 || d1.Sequence != 1 || d1.Coverage.StoryID == event.ID {
		t.Fatal("single-event frame inferred legacy-event coverage")
	}
	p.Text = &storylineWriter{}
	full, err := p.PrepareListening(ctx, d1.Coverage.ID(), "alice", false)
	if err != nil || full.Candidate.ExplanationKind != domain.ExplanationFull {
		t.Fatalf("first frame explanation: %v", err)
	}
	coverage, _ := db.StationCoverage(ctx, p.SnapshotChannel().ID, full.Segment.ID)
	if _, err = db.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "single-full", StationID: coverage.StationID, PublicationID: coverage.PublicationID, SegmentID: coverage.SegmentID, Coverage: coverage.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	report.Excerpt = "A fictional independently observed bypass led to a specified restriction and a new measured outcome."
	report.PublishedAt = now.Add(-time.Minute)
	importAll(t, db, report)
	stories, _ = db.Stories(ctx)
	for _, story := range stories {
		if story.ID == event.ID {
			event = story
		}
	}
	assessment.decision = decision(d1.Frame.ID, true)
	p.Text = assessment
	if changed, err := p.AssessStoryline(ctx, event.ID, "alice", false); err != nil || !changed {
		t.Fatalf("ongoing development: %v %v", changed, err)
	}
	targets, _ = db.FrameTargets(ctx, p.SnapshotChannel().ID)
	if targets[0].Sequence != 2 {
		t.Fatal("meaningful single-event development was not approved")
	}
	p.Text = &storylineWriter{}
	follow, err := p.PrepareListening(ctx, targets[0].Coverage.ID(), "alice", false)
	if err != nil || follow.Candidate.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatalf("single-event follow-up: %v", err)
	}
}

func TestStorylineMissedVersionUsesFrozenPermittedEvidence(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	main := source("trajectory", "Fictional AI control evaluation")
	main.Excerpt = "D1: the fictional evaluation begins with a bounded misuse question."
	primary := acquireScopedReport(t, db, "", "trajectory-primary", topic, main)
	secondary := acquireScopedReport(t, db, "", "trajectory-secondary", topic, source("older-context", "A distinct fictional related control"))
	station := p.SnapshotChannel()
	d1 := approvedFixtureFrame(t, db, station, "frozen-trajectory", false, now.Add(-time.Hour))
	p.Text = &storylineWriter{}
	first, err := p.PrepareListening(ctx, d1.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	coverage, _ := db.StationCoverage(ctx, station.ID, first.Segment.ID)
	if _, err = db.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "missed-d1", StationID: station.ID, PublicationID: coverage.PublicationID, SegmentID: first.Segment.ID, Coverage: coverage.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	secondary.Enabled = false
	if _, err = db.SaveSource(ctx, secondary, secondary.Version, now); err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	selected := []domain.Connection{}
	for _, connection := range connections {
		if connection.SourceID == primary.ID {
			selected = append(selected, connection)
		}
	}
	main.Excerpt = "D2: an independently measured bypass causes a specified restriction."
	main.PublishedAt = now.Add(-2 * time.Minute)
	if _, err = db.ImportSource(ctx, primary, selected, []domain.Article{main}, 0, now); err != nil {
		t.Fatal(err)
	}
	d2 := approvedFixtureFrame(t, db, station, d1.Frame.ID, true, main.PublishedAt)
	main.Excerpt = "D3: the fictional restriction produces a new measured outcome."
	main.PublishedAt = now.Add(-time.Minute)
	if _, err = db.ImportSource(ctx, primary, selected, []domain.Article{main}, 0, now); err != nil {
		t.Fatal(err)
	}
	d3 := approvedFixtureFrame(t, db, station, d1.Frame.ID, true, main.PublishedAt)
	private := main
	private.Excerpt = "FOREIGN PRIVATE report must not enter contextual evidence."
	acquireScopedReport(t, db, "bob", "foreign-trajectory", topic, private)
	writer := &storylineWriter{}
	p.Text = writer
	prepared, err := p.PrepareListening(ctx, d3.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Candidate.ExplanationKind != domain.ExplanationFull {
		t.Fatal("filtered old baseline granted follow-up")
	}
	if len(writer.history) != 1 || writer.history[0].ID() != d2.ID() || writer.history[0].Story.Sources[0].Excerpt != "D2: an independently measured bypass causes a specified restriction." {
		t.Fatalf("frozen intervening evidence missing or replaced: %+v", writer.history)
	}
	variant, err := db.FrameVariantForSegment(ctx, prepared.Segment.ID)
	if err != nil || len(variant.ContextTargetIDs) != 1 || variant.ContextTargetIDs[0] != d2.ID() {
		t.Fatal("context evidence was not pinned immutably", err)
	}
	if len(prepared.Segment.Memories) != 1 || prepared.Segment.Memories[0].Sources[0].Excerpt != writer.history[0].Story.Sources[0].Excerpt {
		t.Fatal("published transcript lost frozen intervening evidence")
	}
}

func TestStorylineEnrichmentAfterApprovalPreparesMissingVariant(t *testing.T) {
	for _, kind := range []string{domain.ExplanationFull, domain.ExplanationFollowUp} {
		for _, revoke := range []string{"source", "capture"} {
			t.Run(kind+"/"+revoke, func(t *testing.T) {
				ctx := context.Background()
				db, p := setup(t)
				topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
				if err != nil {
					t.Fatal(err)
				}
				report := source("approved-enrichment", "Fictional AI control evaluation")
				connector := acquireScopedReport(t, db, "", "approved-enrichment", topic, report)
				connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted evidence"}
				connector, err = db.SaveSource(ctx, connector, connector.Version, now)
				if err != nil {
					t.Fatal(err)
				}
				connections, err := db.Connections(ctx)
				if err != nil {
					t.Fatal(err)
				}
				importReport := func() {
					t.Helper()
					if _, err := db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now); err != nil {
						t.Fatal(err)
					}
				}
				if revoke == "capture" {
					report.FullerEvidence = editorialArticleCapture(connector, report, "Frozen permitted evaluation details.")
					importReport()
				}
				station := p.SnapshotChannel()
				target := approvedFixtureFrame(t, db, station, "enriched-frame", false, report.PublishedAt)
				writer := &storylineWriter{}
				p.Text = writer
				if kind == domain.ExplanationFollowUp {
					first, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
					if err != nil {
						t.Fatal(err)
					}
					if _, err = db.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "enrichment-baseline", StationID: station.ID, PublicationID: first.Candidate.PublicationID, SegmentID: first.Segment.ID, Coverage: target.Coverage}, now); err != nil {
						t.Fatal(err)
					}
					report.Excerpt = "An independently observed fictional bypass causes a new restriction."
					report.PublishedAt = now.Add(-time.Minute)
					if revoke == "capture" {
						report.FullerEvidence = editorialArticleCapture(connector, report, "Frozen permitted restriction details.")
					}
					importReport()
					target = approvedFixtureFrame(t, db, station, target.Frame.ID, true, report.PublishedAt)
				}
				frozen := domain.JSONHash(target)
				// Article capture enriches the same RSS development after approval.
				report.FullerEvidence = editorialArticleCapture(connector, report, "New richer live bytes must not replace the approved explanation evidence.")
				importReport()
				calls := writer.calls
				prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
				if err != nil {
					t.Fatalf("enriched live evidence blocked missing %s: %v", kind, err)
				}
				if writer.calls != calls+2 || prepared.Candidate.ExplanationKind != kind || prepared.Candidate.Coverage != target.Coverage || !prepared.Candidate.FirstEligibleAt.Equal(target.FirstEligibleAt) {
					t.Fatalf("variant changed purchase count, target or age: calls=%d candidate=%+v", writer.calls-calls, prepared.Candidate)
				}
				if domain.JSONHash(prepared.Segment.ReportSources()) != domain.JSONHash(target.Story.Sources) {
					t.Fatal("preparation replaced the approved frozen evidence with enriched live bytes")
				}
				for range 2 {
					again, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
					if err != nil || again.Segment.ID != prepared.Segment.ID || writer.calls != calls+2 {
						t.Fatalf("retry repurchased writer/review or failed: %v, calls=%d", err, writer.calls-calls)
					}
				}
				current, err := db.FrameTargets(ctx, station.ID)
				if err != nil || len(current) != 1 || domain.JSONHash(current[0]) != frozen {
					t.Fatal("enrichment or publication mutated target identity/coverage/age", err)
				}
				if revoke == "source" {
					connector.Enabled = false
				} else {
					connector.FullerEvidence.Enabled = false
				}
				if _, err = db.SaveSource(ctx, connector, connector.Version, now); err != nil {
					t.Fatal(err)
				}
				if _, err = p.PrepareListening(ctx, target.Coverage.ID(), "alice", false); !errors.Is(err, editorial.ErrListeningSelectionChanged) || writer.calls != calls+2 {
					t.Fatalf("revoked %s permission allowed preparation or bought work: %v", revoke, err)
				}
				variant, err := db.FrameVariantForSegment(ctx, prepared.Segment.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err = db.SaveFrameVariant(ctx, variant, prepared.Show, []domain.Segment{prepared.Segment}, station.SettingsVersion, "alice", false); !errors.Is(err, store.ErrConflict) {
					t.Fatalf("persistence accepted revoked %s evidence: %v", revoke, err)
				}
			})
		}
	}
}

func TestStorylineLegacyProduceReusesOnlyPreparedFullVariant(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	writer := &storylineWriter{}
	p.Text = writer
	report := source("legacy-frame", "Fictional AI control evaluation")
	importAll(t, db, report)
	station := p.SnapshotChannel()
	d1 := approvedFixtureFrame(t, db, station, "legacy-frame", false, report.PublishedAt)
	first, err := p.PrepareListening(ctx, d1.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	assertManifest := func(segment domain.Segment, target domain.FrameTarget) {
		t.Helper()
		calls := writer.calls
		show, err := p.Produce(ctx, 1)
		if err != nil || len(show.Items) != 1 || show.Items[0].SegmentID != segment.ID || show.Items[0].Coverage == nil || show.Items[0].Coverage.Coverage != target.Coverage || !show.Items[0].Coverage.FirstEligibleAt.Equal(target.FirstEligibleAt) || writer.calls != calls {
			t.Fatalf("legacy manifest dropped or replaced prepared FULL: %+v, %v; new calls=%d", show, err, writer.calls-calls)
		}
	}
	assertManifest(first.Segment, d1)
	if _, err = db.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "legacy-baseline", StationID: station.ID, PublicationID: first.Candidate.PublicationID, SegmentID: first.Segment.ID, Coverage: d1.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	report.Excerpt = "A measured fictional bypass leads to a new restriction."
	report.PublishedAt = now.Add(-time.Minute)
	importAll(t, db, report)
	d2 := approvedFixtureFrame(t, db, station, d1.Frame.ID, true, report.PublishedAt)
	// The later follow-up is the last published frame; shared manifests need FULL.
	full, err := p.PrepareListening(ctx, d2.Coverage.ID(), "bob", false)
	if err != nil {
		t.Fatal(err)
	}
	p.Now = func() time.Time { return now.Add(time.Minute) }
	follow, err := p.PrepareListening(ctx, d2.Coverage.ID(), "alice", false)
	if err != nil || follow.Candidate.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatalf("follow-up fixture: %v", err)
	}
	assertManifest(full.Segment, d2)
	report.Excerpt = "A subsequent fictional result changes the restriction again."
	report.PublishedAt = now
	importAll(t, db, report)
	d3 := approvedFixtureFrame(t, db, station, d1.Frame.ID, true, report.PublishedAt)
	if _, err = p.PrepareListening(ctx, d3.Coverage.ID(), "alice", false); err != nil {
		t.Fatal(err)
	}
	calls := writer.calls
	if show, err := p.Produce(ctx, 1); err == nil || len(show.Items) != 0 || writer.calls != calls {
		t.Fatalf("legacy shared manifest exposed/generated follow-up-only target: %+v %v", show, err)
	}
}

func TestStorylineSixPriorTargetsExcludeOlderHeardBaseline(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	p.Text = &storylineWriter{}
	report := source("bounded-history", "Fictional AI control evaluation")
	importAll(t, db, report)
	station := p.SnapshotChannel()
	target := approvedFixtureFrame(t, db, station, "bounded-frame", false, report.PublishedAt)
	first, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "oldest-baseline", StationID: station.ID, PublicationID: first.Candidate.PublicationID, SegmentID: first.Segment.ID, Coverage: target.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	for sequence := 2; sequence <= 8; sequence++ {
		report.Excerpt = fmt.Sprintf("D%d: a distinct fictional measured outcome changes the evaluation.", sequence)
		report.PublishedAt = now.Add(time.Duration(sequence-9) * time.Minute)
		importAll(t, db, report)
		target = approvedFixtureFrame(t, db, station, target.Frame.ID, true, report.PublishedAt)
	}
	writer := &storylineWriter{}
	p.Text = writer
	prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
	if err != nil || prepared.Candidate.ExplanationKind != domain.ExplanationFull {
		t.Fatalf("baseline outside six prior targets granted follow-up: %v", err)
	}
	if len(writer.history) != 6 || writer.history[0].Sequence != 2 || writer.history[5].Sequence != 7 {
		t.Fatalf("history is not six chronological prior targets: %+v", writer.history)
	}
	variant, err := db.FrameVariantForSegment(ctx, prepared.Segment.ID)
	if err != nil || len(variant.ContextTargetIDs) != 6 || len(prepared.Segment.Memories) != 1 || len(prepared.Segment.Memories[0].Sources) != 6 {
		t.Fatal("bounded history lost persisted context provenance", err)
	}
	for i, prior := range writer.history {
		if variant.ContextTargetIDs[i] != prior.ID() || prepared.Segment.Memories[0].Sources[i].Excerpt != prior.Story.Sources[0].Excerpt {
			t.Fatal("context provenance or chronological body changed")
		}
	}
}
