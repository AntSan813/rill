package baseline

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"
)

func fixtureForTest(t *testing.T, name string) Fixture {
	t.Helper()
	if name == "public-report" {
		return syntheticPublicCaptureFixture(t)
	}
	data, err := os.ReadFile("../../../testdata/research/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}

func syntheticPublicCaptureFixture(t *testing.T) Fixture {
	t.Helper()
	base := fixtureForTest(t, "synthetic")
	report := base.Observations[0].Report
	report.URL = "https://press.example.invalid/stories/captured-smoke"
	retainedAt := report.RetrievedAt
	fetch1Start := retainedAt
	fetch1End := retainedAt.Add(2 * time.Second)
	fetch2Start := retainedAt.Add(time.Hour)
	fetch2End := fetch2Start.Add(2 * time.Second)
	rawReport, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	retainedHash := SHA256(rawReport)
	inputHash := InputTextHash(report)
	base.ID = "synthetic-public-capture-smoke"
	base.Kind = "local-public-report-capture"
	base.FrozenAt = fetch2End.Add(time.Minute)
	base.Observations = []Observation{
		{
			ID:              "obs-fetch-3",
			Stream:          "public-smoke",
			AvailableAt:     fetch1End,
			ReportVersion:   1,
			Report:          report,
			InputTextSHA256: inputHash,
			Capture: &Capture{
				SourceID:             "source-example-rss",
				SourceVersion:        1,
				SourceFamily:         "rss",
				SourceURL:            "https://press.example.invalid/feed.xml",
				AccessScope:          "public",
				FetchID:              3,
				FetchStartedAt:       fetch1Start,
				FetchFinishedAt:      fetch1End,
				RetainedReportSHA256: retainedHash,
				Transform:            "exact-retained-report",
			},
		},
		{
			ID:              "obs-fetch-5",
			Stream:          "public-smoke",
			AvailableAt:     fetch2End,
			ReportVersion:   2,
			Report:          report,
			InputTextSHA256: inputHash,
			Capture: &Capture{
				SourceID:             "source-example-rss",
				SourceVersion:        1,
				SourceFamily:         "rss",
				SourceURL:            "https://press.example.invalid/feed.xml",
				AccessScope:          "public",
				FetchID:              5,
				FetchStartedAt:       fetch2Start,
				FetchFinishedAt:      fetch2End,
				RetainedReportSHA256: retainedHash,
				Transform:            "exact-retained-report",
			},
		},
	}
	return base
}

func TestFrozenCounterexamplesCallCurrentRulesWithoutMutatingEvidence(t *testing.T) {
	fixture := fixtureForTest(t, "synthetic")
	before, _ := json.Marshal(fixture)
	run, err := Replay(fixture, "test-dataset", Provenance{})
	if err != nil {
		t.Fatal(err)
	}
	// These deliberately authored witnesses preserve observed baseline behavior,
	// including failures. They are not expected semantic or human-gold answers.
	want := map[string]string{
		"retrieval-only":                "no_development",
		"punctuation-only":              "development",
		"exact-corroboration":           "no_development",
		"number-correction-same-report": "development",
		"number-correction-new-report":  "no_development",
		"paraphrased-title":             "new_story",
		"single-digit-version":          "no_development",
	}
	for _, row := range run.Decisions {
		if len(row.Comparisons) == 0 {
			if row.MatchedStoryIndex != -1 || row.Decision != "new_story" {
				t.Fatalf("stream %s did not start independently: %+v", row.Stream, row)
			}
			continue
		}
		if row.Decision != want[row.Stream] {
			t.Errorf("%s observed %s, expected frozen diagnostic %s", row.Stream, row.Decision, want[row.Stream])
		}
		if row.Stream == "paraphrased-title" && (row.MatchedStoryIndex != -1 || row.Comparisons[0].DevelopmentIfAssociated) {
			t.Fatal("unmatched paraphrase must keep conditional development separate from new-story output")
		}
	}
	after, _ := json.Marshal(fixture)
	if string(before) != string(after) {
		t.Fatal("research replay modified frozen evidence")
	}
	if run.AnnotationStatus != "unlabeled" || run.AnnotationEntries != 0 {
		t.Fatal("synthetic intent was counted as a human annotation")
	}
}

func TestChronologicalPrefixHasNoFutureEvidenceAndTiesUseDeclaredOrder(t *testing.T) {
	fixture := fixtureForTest(t, "synthetic")
	first := fixture.Observations[0]
	first.Stream = "tie-and-prefix"
	first.ID, first.Report.ID = "first", "report-a"
	// Distinct identities keep this fixture about lexical tie ordering. A
	// shared capture URL now associates reports before title matching.
	first.Report.URL = "https://fixture.example/tie-first"
	first.Report.Title = "alpha beta gamma delta epsilon zeta eta theta"
	first.InputTextSHA256 = InputTextHash(first.Report)
	second := first
	second.ID, second.Report.ID = "second", "report-b"
	second.Report.URL = "https://fixture.example/tie-second"
	second.AvailableAt = first.AvailableAt.Add(time.Minute)
	second.Report.RetrievedAt = second.AvailableAt
	second.Report.Title = "alpha beta gamma delta epsilon zeta eta iota"
	second.InputTextSHA256 = InputTextHash(second.Report)
	third := second
	third.ID, third.Report.ID = "third", "report-c"
	third.Report.URL = "https://fixture.example/tie-third"
	third.AvailableAt = second.AvailableAt.Add(time.Minute)
	third.Report.RetrievedAt = third.AvailableAt
	third.Report.Title = "alpha beta gamma delta epsilon zeta eta theta iota"
	third.InputTextSHA256 = InputTextHash(third.Report)
	fixture.Observations = []Observation{first, second}
	prefix, err := Replay(fixture, "test-dataset", Provenance{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.Observations = append(fixture.Observations, third)
	full, err := Replay(fixture, "test-dataset", Provenance{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(prefix.Decisions, full.Decisions[:2]) {
		t.Fatal("later evidence changed an earlier decision")
	}
	if full.Decisions[1].MatchedStoryIndex != -1 || full.Decisions[2].MatchedStoryIndex != 0 || len(full.Decisions[2].Comparisons) != 2 {
		t.Fatalf("declared first-observed tie order was not preserved: %+v", full.Decisions)
	}
	if full.Decisions[2].Comparisons[0].TitleSimilarity != full.Decisions[2].Comparisons[1].TitleSimilarity {
		t.Fatal("test did not create the intended lexical tie")
	}
}

func TestPublicSmokePreservesFetchAvailabilityAndRetainedTime(t *testing.T) {
	fixture := fixtureForTest(t, "public-report")
	run, err := Replay(fixture, "test-dataset", Provenance{})
	if err != nil {
		t.Fatal(err)
	}
	first, second := run.Decisions[0], run.Decisions[1]
	if !first.RetainedRetrievedAt.Equal(second.RetainedRetrievedAt) || !second.AvailableAt.After(first.AvailableAt) {
		t.Fatal("an unchanged retained version must keep its acquisition time while fetch observations advance")
	}
	if first.FetchID != 3 || second.FetchID != 5 || second.ReportVersion != 2 || second.Decision != "no_development" {
		t.Fatalf("unexpected recorded provenance smoke: %+v", run.Decisions)
	}
	if fixture.Observations[0].Capture.RetainedReportSHA256 != fixture.Observations[1].Capture.RetainedReportSHA256 || fixture.Observations[0].FullText != nil || len(fixture.Annotations) != 0 {
		t.Fatal("smoke fabricated changed evidence, fuller text or annotations")
	}
}

func TestRejectsChangedTextUnorderedEvidenceAndPrivateCapture(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		change  func(*Fixture)
	}{
		{"changed-text-with-old-hash", "synthetic", func(f *Fixture) { f.Observations[0].Report.Excerpt += "corrupt" }},
		{"future-then-earlier-input", "synthetic", func(f *Fixture) {
			f.Observations[0], f.Observations[1] = f.Observations[1], f.Observations[0]
		}},
		{"private-capture", "public-report", func(f *Fixture) { f.Observations[0].Capture.AccessScope = "private" }},
		{"absent-human-provenance", "synthetic", func(f *Fixture) {
			f.AnnotationStatus = "human-pilot"
			f.Annotations = []Annotation{{Task: "material_change", Label: "true", ObservationIDs: []string{f.Observations[0].ID}}}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := fixtureForTest(t, test.fixture)
			test.change(&fixture)
			if _, err := Replay(fixture, "test-dataset", Provenance{}); err == nil {
				t.Fatal("invalid evidence was accepted")
			}
		})
	}
}
