package editorial_test

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
)

func TestListeningPreparedSuccessorKeepsItsRankAtBoundary(t *testing.T) {
	for _, breaking := range []bool{false, true} {
		name := "fresh"
		if breaking {
			name = "fresh_breaking"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			channel, err := db.EnsureChannel(ctx, p.SnapshotChannel())
			if err != nil {
				t.Fatal(err)
			}
			p.SetChannel(channel)
			importAll(t, db, source("active", "Atlas releases language model weights"), source("next", "University studies robot navigation"), source("later", "Chip factory expands manufacturing capacity"))
			stories, err := db.Stories(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, story := range stories {
				importance := .5
				if story.Title == "Atlas releases language model weights" {
					importance = 1
				}
				if _, err = db.SetEditorial(ctx, story.ID, importance, breaking); err != nil {
					t.Fatal(err)
				}
			}
			writer := &generated{}
			p.Text = writer
			pool, err := p.ListeningPool(ctx, "listener", false, now)
			if err != nil {
				t.Fatal(err)
			}
			initial := editorial.SelectListening(channel, pool, editorial.ListeningOptions{}, now)
			active, err := p.PrepareListening(ctx, initial.Selected.CoverageID, "listener", false)
			if err != nil {
				t.Fatal(err)
			}
			options := editorial.ListeningOptions{ActivePublicationID: active.Candidate.PublicationID, KnownCoverageIDs: initial.KnownCoverage, BaselineComplete: boolPointer(true)}
			pool, err = p.ListeningPool(ctx, "listener", false, now)
			if err != nil {
				t.Fatal(err)
			}
			ahead := editorial.SelectListening(channel, pool, options, now)
			prepared, err := p.PrepareListening(ctx, ahead.Selected.CoverageID, "listener", false)
			if err != nil {
				t.Fatal(err)
			}
			boundaryAt := now.Add(3 * time.Minute)
			pool, err = p.ListeningPool(ctx, "listener", false, boundaryAt)
			if err != nil {
				t.Fatal(err)
			}
			before := domain.JSONHash(pool)
			options.ActivePublicationID = ""
			options.CompletedCoverageIDs = []string{active.Candidate.CoverageID}
			boundary := editorial.SelectListening(channel, pool, options, boundaryAt)
			if boundary.Selected == nil || boundary.Selected.CoverageID != prepared.Candidate.CoverageID || !boundary.Selected.ScriptReady || boundary.IncomingCount == nil || *boundary.IncomingCount != 0 {
				t.Fatalf("preparation displaced %s: boundary=%+v", prepared.Candidate.CoverageID, boundary.Selected)
			}
			if boundary.Selected.Selection.Score.Mode != 0 || writer.calls != 4 || before != domain.JSONHash(pool) {
				t.Fatal("listener ranking kept station mode, called providers or mutated the pool")
			}
			preview, err := p.Preview(ctx)
			if err != nil || preview.Items[0].Mode != "new" || preview.Items[0].Selection.Score.Mode != 2 || preview.Items[0].StoryID == prepared.Candidate.StoryID {
				t.Fatal("listener scoring changed the producer's edition ranking", preview, err)
			}
		})
	}
}

func TestListeningEditorialFlagCannotMakePublishedCoverageBreaking(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	channel, err := db.EnsureChannel(ctx, p.SnapshotChannel())
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	importAll(t, db, source("flag", "Atlas model announcement"))
	writer := &generated{}
	p.Text = writer
	pool, err := p.ListeningPool(ctx, "listener", false, now)
	if err != nil || len(pool) != 1 || pool[0].Breaking {
		t.Fatal("fixture started as breaking", pool, err)
	}
	prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "listener", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetEditorial(ctx, pool[0].StoryID, pool[0].Story.Importance, true); err != nil {
		t.Fatal(err)
	}
	pool, err = p.ListeningPool(ctx, "listener", false, now)
	if err != nil || len(pool) != 1 || pool[0].Breaking || pool[0].CoverageID != prepared.Candidate.CoverageID || !pool[0].FirstEligibleAt.Equal(prepared.Candidate.FirstEligibleAt) || writer.calls != 2 {
		t.Fatal("editorial flag renewed unchanged published coverage", pool, err)
	}
}

func listeningCandidate(station, story string, age time.Duration, score float64, ready bool) editorial.ListeningCandidate {
	key := domain.CoverageKey{StationID: station, StoryID: story, Development: 1}
	return editorial.ListeningCandidate{Coverage: key, CoverageID: key.ID(), StoryID: story, PublicationID: domain.Hash("publication", station, story), SegmentID: domain.Hash("segment", station, story), FirstEligibleAt: now.Add(-age), ScriptReady: ready, AudioReady: ready, Story: domain.Story{ID: story, Labels: []string{"AI"}}, Selection: domain.Selection{Score: domain.SelectionScore{Importance: score, Total: score}}}
}

func boolPointer(value bool) *bool { return &value }

func TestListeningReadyUnheardBeyondBatchPlaysWhileFresherCoveragePrepares(t *testing.T) {
	channel := domain.DefaultChannel()
	policy := channel.CurationSettings()
	policy.StoriesPerShow = 1
	channel.Curation = &policy
	depth := 2
	latest := listeningCandidate(channel.ID, "newest-pending", time.Minute, 100, false)
	second := listeningCandidate(channel.ID, "second-pending", time.Hour, 90, false)
	third := listeningCandidate(channel.ID, "third-pending", 2*time.Hour, 80, false)
	ready := listeningCandidate(channel.ID, "older-ready", 48*time.Hour, 5, true)
	later := listeningCandidate(channel.ID, "lower-ranked-ready", 72*time.Hour, 1, true)
	pool := []editorial.ListeningCandidate{latest, second, third, ready, later}
	before := domain.JSONHash(pool)
	options := editorial.ListeningOptions{PreparationDepth: &depth, KnownCoverageIDs: []string{second.CoverageID, third.CoverageID, ready.CoverageID, later.CoverageID}, BaselineComplete: boolPointer(true)}
	selection := editorial.SelectListening(channel, pool, options, now)
	if selection.State != "ready" || selection.Selected == nil || selection.Selected.CoverageID != ready.CoverageID || selection.Selected.PublicationID != ready.PublicationID || selection.Selected.Mode != ready.Mode || !selection.Selected.FirstEligibleAt.Equal(ready.FirstEligibleAt) {
		t.Fatalf("pending batch hid an eligible immutable recording: %+v", selection)
	}
	if len(selection.Upcoming) != 1 || selection.Upcoming[0].CoverageID != later.CoverageID {
		t.Fatalf("ready stories lost their existing order: %+v", selection.Upcoming)
	}
	if len(selection.ProductionTargets) != depth || selection.ProductionTargets[0].CoverageID != latest.CoverageID || selection.ProductionTargets[1].CoverageID != second.CoverageID {
		t.Fatalf("playback fallback displaced bounded production: %+v", selection.ProductionTargets)
	}
	if selection.IncomingCount == nil || *selection.IncomingCount != 1 || selection.Incoming[0] != latest.CoverageID || len(selection.KnownCoverage) != len(pool) || domain.JSONHash(pool) != before {
		t.Fatal("readiness changed the arrival baseline or source pool", selection)
	}
	// Once recorded, the highest-scoring ready story wins the next boundary;
	// incoming telemetry does not create an ordering tier or a heard fact.
	pool[0].ScriptReady, pool[0].AudioReady = true, true
	options.ActivePublicationID = ready.PublicationID
	options.CompletedCoverageIDs = []string{ready.CoverageID}
	boundary := editorial.SelectListening(channel, pool, options, now.Add(time.Minute))
	if boundary.Selected == nil || boundary.Selected.CoverageID != latest.CoverageID || boundary.State != "ready" || boundary.IncomingCount == nil || *boundary.IncomingCount != 1 {
		t.Fatalf("finished background story did not take the next boundary: %+v", boundary)
	}
}

func TestListeningProductionTargetsRespectEligibilityAndSavedDepth(t *testing.T) {
	channel := domain.DefaultChannel()
	active := listeningCandidate(channel.ID, "active", time.Minute, 100, false)
	heard := listeningCandidate(channel.ID, "heard", time.Minute, 90, false)
	passed := listeningCandidate(channel.ID, "passed", time.Minute, 80, false)
	completed := listeningCandidate(channel.ID, "completed", time.Minute, 70, false)
	first := listeningCandidate(channel.ID, "first", time.Minute, 60, false)
	second := listeningCandidate(channel.ID, "script-without-recording", time.Minute, 50, false)
	second.ScriptReady = true
	pool := []editorial.ListeningCandidate{active, heard, passed, completed, first, second}
	for _, depth := range []int{0, 1, 2} {
		options := editorial.ListeningOptions{PreparationDepth: &depth, ActivePublicationID: active.PublicationID, Heard: map[string]bool{heard.CoverageID: true}, PassedCoverageIDs: []string{passed.CoverageID}, CompletedCoverageIDs: []string{completed.CoverageID}}
		selection := editorial.SelectListening(channel, pool, options, now)
		if selection.Selected == nil || selection.Selected.CoverageID != first.CoverageID || selection.State != "preparing" || len(selection.ProductionTargets) != depth {
			t.Fatalf("depth %d lost pending coverage or eligibility: %+v", depth, selection)
		}
		for i, candidate := range selection.ProductionTargets {
			if candidate.CoverageID != []string{first.CoverageID, second.CoverageID}[i] {
				t.Fatalf("depth %d prepared excluded coverage: %+v", depth, selection.ProductionTargets)
			}
		}
	}
}

func TestListeningProductionPlanningUsesScoreInsteadOfReadyFallback(t *testing.T) {
	channel := domain.DefaultChannel()
	leader := listeningCandidate(channel.ID, "fresh-production-leader", time.Hour, 5, false)
	backlog := listeningCandidate(channel.ID, "ordinary-pending", 48*time.Hour, 100, false)
	ready := listeningCandidate(channel.ID, "ready-playback", 48*time.Hour, 90, true)
	pool := []editorial.ListeningCandidate{backlog, ready, leader}
	depth := 0
	options := editorial.ListeningOptions{PreparationDepth: &depth}
	playback := editorial.SelectListening(channel, pool, options, now)
	if playback.Selected == nil || playback.Selected.CoverageID != ready.CoverageID || playback.State != "ready" {
		t.Fatal("default listener policy lost its ready recording", playback)
	}
	options.RankForProduction = true
	planned := editorial.SelectListening(channel, pool, options, now)
	// Removing the fresh tier lets the older, higher-scoring pending story lead
	// production, while listener playback still takes its ready fallback.
	if planned.Selected == nil || planned.Selected.CoverageID != backlog.CoverageID || planned.State != "preparing" || len(planned.ProductionTargets) != 0 {
		t.Fatal("background planning followed playback readiness or browser lookahead depth", planned)
	}
	pool[0].ScriptReady, pool[0].AudioReady = true, true
	planned = editorial.SelectListening(channel, pool, options, now)
	// Recording the score leader does not change the shared production rank.
	if planned.Selected == nil || planned.Selected.CoverageID != backlog.CoverageID || planned.State != "ready" {
		t.Fatal("a completed leader advanced production into ordinary pending backlog", planned)
	}
}

func TestListeningSavedPreparationFailureStaysUnheardWithoutBlockingUsableWork(t *testing.T) {
	for _, state := range []string{"failed", "rejected"} {
		t.Run(state, func(t *testing.T) {
			channel := domain.DefaultChannel()
			failed := listeningCandidate(channel.ID, "failed-leader", time.Hour, 100, false)
			failed.Breaking = true
			failed.Preparation = &editorial.ListeningPreparation{ID: domain.Hash("saved-operation"), State: state, Stage: "review", Code: "editorial_review_rejected", Message: "This story could not finish preparation."}
			pending := listeningCandidate(channel.ID, "usable-pending", 48*time.Hour, 1, false)
			pool := []editorial.ListeningCandidate{failed, pending}
			before := domain.JSONHash(pool)
			depth := 1
			options := editorial.ListeningOptions{PreparationDepth: &depth, Heard: map[string]bool{"other-heard-coverage": true}, PassedCoverageIDs: []string{"other-passed-coverage"}, BaselineComplete: boolPointer(true)}
			selection := editorial.SelectListening(channel, pool, options, now)
			if selection.Selected == nil || selection.Selected.CoverageID != pending.CoverageID || selection.State != "preparing" || len(selection.ProductionTargets) != 1 || selection.ProductionTargets[0].CoverageID != pending.CoverageID {
				t.Fatalf("saved %s leader blocked usable preparation: %+v", state, selection)
			}
			if len(selection.Upcoming) != 1 || selection.Upcoming[0].CoverageID != failed.CoverageID || selection.Upcoming[0].Preparation.Message != failed.Preparation.Message || selection.IncomingCount == nil || *selection.IncomingCount != 2 || len(selection.KnownCoverage) != 2 {
				t.Fatal("failure disappeared or changed arrival/history facts", selection)
			}
			if domain.JSONHash(pool) != before || len(options.Heard) != 1 || !options.Heard["other-heard-coverage"] || len(options.PassedCoverageIDs) != 1 || options.PassedCoverageIDs[0] != "other-passed-coverage" {
				t.Fatal("failure handling mutated the pool or marked coverage heard/passed")
			}
			onlyFailure := editorial.SelectListening(channel, pool[:1], options, now)
			if onlyFailure.Selected == nil || onlyFailure.Selected.CoverageID != failed.CoverageID || onlyFailure.State == "caught_up" || len(onlyFailure.ProductionTargets) != 0 {
				t.Fatal("terminal-only remainder was erased, retried or labeled caught up", onlyFailure)
			}
			options.RankForProduction = true
			background := editorial.SelectListening(channel, pool, options, now)
			if background.Selected == nil || background.Selected.CoverageID != pending.CoverageID {
				t.Fatal("rejected background leader blocked usable pending work", background)
			}
			pool[0].ScriptReady, pool[0].AudioReady = true, true
			options.RankForProduction = false
			cached := editorial.SelectListening(channel, pool, options, now)
			if cached.Selected == nil || cached.Selected.CoverageID != failed.CoverageID || cached.State != "ready" {
				t.Fatal("historical failure hid a complete authorized recording", cached)
			}
		})
	}
}

func TestListeningProductionSkipsBackoffButReopensTransientOutcomes(t *testing.T) {
	for _, test := range []struct {
		state      string
		code       string
		generation int
		skip       bool
	}{
		{"waiting", "provider_busy", 1, true},
		{"rejected", "editorial_review_rejected", 1, true},
		{"failed", "provider_busy", 1, false},
		{"failed", "station_budget_exhausted", 1, false},
		{"expired", "workflow_deadline_exceeded", 2, false},
		{"expired", "workflow_attempts_exhausted", 3, true},
	} {
		t.Run(test.state+"_"+test.code, func(t *testing.T) {
			channel := domain.DefaultChannel()
			leader := listeningCandidate(channel.ID, "leader", time.Hour, 100, false)
			leader.Preparation = &editorial.ListeningPreparation{ID: "operation", State: test.state, Code: test.code, Generation: test.generation, RetryAt: now.Add(time.Minute)}
			other := listeningCandidate(channel.ID, "other", time.Hour, 1, false)
			selection := editorial.SelectListening(channel, []editorial.ListeningCandidate{leader, other}, editorial.ListeningOptions{RankForProduction: true}, now)
			want := leader.CoverageID
			if test.skip {
				want = other.CoverageID
			}
			if selection.Selected == nil || selection.Selected.CoverageID != want {
				t.Fatal("production did not apply saved outcome semantics", selection.Selected)
			}
			if test.skip {
				for _, target := range selection.ProductionTargets {
					if target.CoverageID == leader.CoverageID {
						t.Fatal("backoff/rejected story consumed a production slot")
					}
				}
			}
		})
	}
}

func TestListeningPendingDiversityDoesNotChangeReadyRecordingRank(t *testing.T) {
	channel := domain.DefaultChannel()
	pending := listeningCandidate(channel.ID, "pending-robotics", time.Hour, 10, false)
	ready := listeningCandidate(channel.ID, "ready-robotics", time.Hour, 9, true)
	other := listeningCandidate(channel.ID, "ready-security", time.Hour, 8.6, true)
	pending.Story.Labels, ready.Story.Labels, other.Story.Labels = []string{"Robotics"}, []string{"Robotics"}, []string{"Security"}
	baseline := editorial.SelectListening(channel, []editorial.ListeningCandidate{ready, other}, editorial.ListeningOptions{}, now)
	pool := []editorial.ListeningCandidate{pending, ready, other}
	selection := editorial.SelectListening(channel, pool, editorial.ListeningOptions{}, now)
	if selection.Selected == nil || baseline.Selected == nil || selection.Selected.CoverageID != baseline.Selected.CoverageID || selection.Selected.CoverageID != ready.CoverageID || selection.Selected.Selection.Score.DiversityPenalty != 0 {
		t.Fatal("an unplayed pending story penalized the normal ready leader", baseline.Selected, selection.Selected)
	}
	if len(selection.ProductionTargets) == 0 || selection.ProductionTargets[0].CoverageID != pending.CoverageID {
		t.Fatal("separate ready ranking changed the pending production target", selection)
	}
	background := editorial.SelectListening(channel, pool, editorial.ListeningOptions{RankForProduction: true}, now)
	if background.Selected == nil || background.Selected.CoverageID != pending.CoverageID {
		t.Fatal("ready playback ranking changed the original background leader", background)
	}
}

func TestListeningReadyBacklogPlaysWhileArrivalsPrepareInPriorityOrder(t *testing.T) {
	channel := domain.DefaultChannel()
	old := listeningCandidate(channel.ID, "old-active", 48*time.Hour, 100, true)
	backlog := listeningCandidate(channel.ID, "known-breaking", time.Hour, 99, true)
	backlog.Breaking = true
	c := listeningCandidate(channel.ID, "new-unscripted-c", 48*time.Hour, 4, false)
	d := listeningCandidate(channel.ID, "new-unscripted-d", 72*time.Hour, 3, false)
	options := editorial.ListeningOptions{ActivePublicationID: old.PublicationID, KnownCoverageIDs: []string{old.CoverageID, backlog.CoverageID}, BaselineComplete: boolPointer(true)}
	selection := editorial.SelectListening(channel, []editorial.ListeningCandidate{backlog, old, d, c}, options, now)
	if selection.Selected == nil || selection.Selected.StoryID != backlog.StoryID || selection.State != "ready" || selection.IncomingCount == nil || *selection.IncomingCount != 2 {
		t.Fatalf("unscripted arrivals blocked ready unheard backlog: %+v", selection)
	}
	if len(selection.Upcoming) != 2 || selection.Upcoming[0].StoryID != c.StoryID || selection.Upcoming[1].StoryID != d.StoryID || len(selection.ProductionTargets) != 2 || selection.ProductionTargets[0].StoryID != c.StoryID || selection.ProductionTargets[1].StoryID != d.StoryID {
		t.Fatalf("pending arrivals lost scored ordering: %+v", selection.Upcoming)
	}
	initial := editorial.SelectListening(channel, []editorial.ListeningCandidate{old, backlog}, editorial.ListeningOptions{}, now)
	if initial.IncomingCount == nil || *initial.IncomingCount != 0 || initial.Selected.StoryID != backlog.StoryID {
		t.Fatalf("initial backlog was labeled incoming: %+v", initial)
	}
}

func TestListeningExactActiveCoverageSurvivesStyleReplacementOutsidePool(t *testing.T) {
	channel := domain.DefaultChannel()
	style := listeningCandidate(channel.ID, "active-story", time.Hour, 10, true)
	style.PublicationID = domain.Hash("new-style-publication")
	other := listeningCandidate(channel.ID, "next-story", 48*time.Hour, 1, true)
	options := editorial.ListeningOptions{ActivePublicationID: domain.Hash("superseded-active"), ActiveCoverageID: style.CoverageID}
	selection := editorial.SelectListening(channel, []editorial.ListeningCandidate{style, other}, options, now)
	if selection.Selected == nil || selection.Selected.StoryID != other.StoryID {
		t.Fatalf("style replacement requeued the active coverage: %+v", selection)
	}
	options.CompletedCoverageIDs = []string{other.CoverageID}
	if result := editorial.SelectListening(channel, []editorial.ListeningCandidate{style, other}, options, now); result.State != "caught_up" || result.Selected != nil {
		t.Fatalf("pending completion temporarily reopened coverage: %+v", result)
	}
}

func TestListeningRunBaselineUnionDoesNotInventArrivalOnReappearance(t *testing.T) {
	channel := domain.DefaultChannel()
	a := listeningCandidate(channel.ID, "temporarily-outside-source-selection", 48*time.Hour, 10, true)
	b := listeningCandidate(channel.ID, "still-selected", time.Hour, 1, true)
	options := editorial.ListeningOptions{KnownCoverageIDs: []string{a.CoverageID, b.CoverageID}, BaselineComplete: boolPointer(true)}
	missing := editorial.SelectListening(channel, []editorial.ListeningCandidate{b}, options, now)
	if len(missing.KnownCoverage) != 2 || missing.IncomingCount == nil || *missing.IncomingCount != 0 {
		t.Fatalf("poll discarded known coverage outside current pool: %+v", missing)
	}
	options.KnownCoverageIDs = missing.KnownCoverage
	returned := editorial.SelectListening(channel, []editorial.ListeningCandidate{a, b}, options, now)
	if returned.IncomingCount == nil || *returned.IncomingCount != 0 {
		t.Fatalf("source/config reread manufactured an arrival: %+v", returned)
	}
}

func TestListeningPassIsTemporaryAndIncompleteBaselineNeverCountsBacklog(t *testing.T) {
	channel := domain.DefaultChannel()
	a := listeningCandidate(channel.ID, "skip-story", time.Hour, 1, true)
	// A run-local pass alone does not persist a skip telemetry row. Persisted
	// skips join HeardCoverage at the store boundary in separate regression tests.
	passed := editorial.SelectListening(channel, []editorial.ListeningCandidate{a}, editorial.ListeningOptions{PassedCoverageIDs: []string{a.CoverageID}}, now)
	if passed.State != "passed_for_now" || passed.Selected != nil {
		t.Fatalf("skip became completion or replay: %+v", passed)
	}
	if nextRun := editorial.SelectListening(channel, []editorial.ListeningCandidate{a}, editorial.ListeningOptions{}, now); nextRun.Selected == nil {
		t.Fatal("skip permanently suppressed coverage")
	}
	pool := make([]editorial.ListeningCandidate, editorial.ListeningBaselineLimit+1)
	for i := range pool {
		pool[i] = listeningCandidate(channel.ID, domain.Hash("large-pool", time.Unix(int64(i), 0).String()), 48*time.Hour, float64(i), true)
	}
	large := editorial.SelectListening(channel, pool, editorial.ListeningOptions{BaselineComplete: boolPointer(true)}, now)
	if large.BaselineComplete || large.IncomingCount != nil || len(large.Incoming) != 0 || len(large.KnownCoverage) != 0 || large.Selected == nil {
		t.Fatalf("oversized pool silently truncated/count mislabeled: %+v", large)
	}
	incomplete := editorial.SelectListening(channel, []editorial.ListeningCandidate{a}, editorial.ListeningOptions{BaselineComplete: boolPointer(false)}, now)
	if incomplete.BaselineComplete || incomplete.IncomingCount != nil || incomplete.CountUnavailableReason != "client_baseline_incomplete" {
		t.Fatalf("incomplete client baseline guessed incoming: %+v", incomplete)
	}
}

func TestListeningConfiguredBatchDoesNotLimitIncomingPool(t *testing.T) {
	channel := domain.DefaultChannel()
	pool := make([]editorial.ListeningCandidate, 20)
	for i := range pool {
		pool[i] = listeningCandidate(channel.ID, domain.Hash("batch-pool", time.Unix(int64(i), 0).String()), time.Hour, float64(i), true)
	}
	for _, count := range []int{1, 3, 15} {
		policy := channel.CurationSettings()
		policy.StoriesPerShow = count
		channel.Curation = &policy
		selection := editorial.SelectListening(channel, pool, editorial.ListeningOptions{BaselineComplete: boolPointer(true)}, now)
		if selection.Selected == nil || selection.Selected.CoverageID != pool[19].CoverageID || len(selection.Upcoming) != max(count, domain.DefaultDeveloperSettings().PreparationDepth)-1 {
			t.Fatalf("configured batch %d was ignored: %+v", count, selection)
		}
		if selection.IncomingCount == nil || *selection.IncomingCount != len(pool) || len(selection.KnownCoverage) != len(pool) {
			t.Fatalf("batch %d became an incoming/eligibility limit: %+v", count, selection)
		}
	}
}

func TestListeningRetainsPreparedOrderExceptFreshBreaking(t *testing.T) {
	channel := domain.DefaultChannel()
	a := listeningCandidate(channel.ID, "prepared-first", time.Hour, 1, true)
	b := listeningCandidate(channel.ID, "prepared-second", time.Hour, 2, true)
	drift := listeningCandidate(channel.ID, "score-drift", time.Hour, 100, false)
	options := editorial.ListeningOptions{PreparedCoverageIDs: []string{a.CoverageID, b.CoverageID}, KnownCoverageIDs: []string{a.CoverageID, b.CoverageID, drift.CoverageID}, BaselineComplete: boolPointer(true)}
	pool := []editorial.ListeningCandidate{drift, b, a}
	before := domain.JSONHash(pool)
	stable := editorial.SelectListening(channel, pool, options, now)
	if stable.Selected.CoverageID != a.CoverageID || stable.Upcoming[0].CoverageID != b.CoverageID || before != domain.JSONHash(pool) {
		t.Fatal("score drift displaced or mutated prepared coverage", stable)
	}
	for _, breaking := range []bool{false, true} {
		injected := listeningCandidate(channel.ID, "injected", time.Hour, .1, false)
		injected.Breaking = breaking
		request := options
		if breaking {
			request.KnownCoverageIDs = append(append([]string{}, options.KnownCoverageIDs...), injected.CoverageID)
		}
		value := editorial.SelectListening(channel, append(pool, injected), request, now)
		// Arrival alone no longer interrupts pins or jumps ahead of higher scores;
		// fresh breaking still injects, but pending work cannot displace ready pins.
		productionID := drift.CoverageID
		if breaking {
			productionID = injected.CoverageID
		}
		if value.Selected.CoverageID != a.CoverageID || value.Upcoming[0].CoverageID != b.CoverageID || value.ProductionTargets[0].CoverageID != productionID {
			t.Fatal("pending injection displaced ready work or lost production priority", value)
		}
		injected.ScriptReady, injected.AudioReady = true, true
		value = editorial.SelectListening(channel, append(pool, injected), request, now)
		want := []string{a.CoverageID, b.CoverageID, injected.CoverageID}
		if breaking {
			want = []string{injected.CoverageID, a.CoverageID, b.CoverageID}
		}
		// A ready arrival follows the retained order; only fresh breaking precedes it.
		if value.Selected.CoverageID != want[0] || value.Upcoming[0].CoverageID != want[1] || value.Upcoming[1].CoverageID != want[2] || !value.Upcoming[0].AudioReady || !value.Upcoming[1].ScriptReady {
			t.Fatal("ready injection discarded prepared work", value)
		}
		request.CompletedCoverageIDs = []string{injected.CoverageID}
		request.KnownCoverageIDs = value.KnownCoverage
		after := editorial.SelectListening(channel, append(pool, injected), request, now)
		if after.Selected.CoverageID != a.CoverageID || after.Upcoming[0].CoverageID != b.CoverageID {
			t.Fatal("injection did not resume retained order", after)
		}
	}
	options.PassedCoverageIDs = []string{a.CoverageID}
	if value := editorial.SelectListening(channel, pool, options, now); value.Selected.CoverageID != b.CoverageID {
		t.Fatal("pin revived passed coverage", value)
	}
}

func TestEditionsNeverWriteMissingScripts(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	importAll(t, db, source("a", "Atlas model release"), source("b", "Robotics navigation research"))
	p.Text, p.Memory = forbiddenPreviewText{}, forbiddenPreviewMemory{}
	if _, err := p.ProduceConfigured(ctx); err == nil {
		t.Fatal("missing scripts became an edition")
	}
	if _, err := p.Produce(ctx, 2); err == nil {
		t.Fatal("explicit edition wrote scripts")
	}
	if _, err := p.Continue(ctx, 2, nil); err == nil {
		t.Fatal("legacy continuation wrote scripts")
	}
	pool, err := p.ListeningPool(ctx, "listener", false, now)
	if err != nil {
		t.Fatal(err)
	}
	p.Text, p.Memory = &generated{}, editorial.LocalMemory{Reader: db}
	prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "listener", false)
	if err != nil {
		t.Fatal(err)
	}
	p.Text, p.Memory = forbiddenPreviewText{}, forbiddenPreviewMemory{}
	show, err := p.ProduceConfigured(ctx)
	if err != nil || len(show.Items) != 1 || show.Items[0].SegmentID != prepared.Segment.ID {
		t.Fatal("edition lost prepared content", show, err)
	}
	if pending, err := db.NeedsPipelineEdition(ctx, p.SnapshotChannel().ID); err != nil || !pending {
		t.Fatal("subset acknowledged unwritten reporting", pending, err)
	}
	limited, err := p.Produce(ctx, 1)
	if err != nil || len(limited.Items) != 1 || limited.Items[0].SegmentID != prepared.Segment.ID {
		t.Fatal("unwritten ranking displaced a prepared edition manifest", limited, err)
	}
}
