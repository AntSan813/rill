package editorial

import (
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

func planStation(depth string) domain.Channel {
	station := domain.DefaultChannel()
	policy := station.CurationSettings()
	policy.PreferredDepth = depth
	policy.AllowedFormats = []string{domain.FormatDiscussion, domain.FormatExplainer, domain.FormatCritique, domain.FormatQuickTake}
	station.Curation = &policy
	return station
}
func planEvidence(class string) []domain.Article {
	switch class {
	case "thin":
		return []domain.Article{{Excerpt: evidenceWords(60)}}
	case "normal":
		return []domain.Article{{Excerpt: evidenceWords(200)}}
	default:
		return []domain.Article{{Excerpt: evidenceWords(800)}}
	}
}
func TestPlanStoryDepthEvidenceAndLongForm(t *testing.T) {
	longForm := map[string]map[string]string{
		"auto":     {"mention": "not_permitted", "segment": "permitted", "deep": "preferred", "": "permitted"},
		"deep":     {"mention": "not_permitted", "segment": "preferred", "deep": "preferred", "": "preferred"},
		"brief":    {"mention": "not_permitted", "segment": "not_permitted", "deep": "not_permitted", "": "not_permitted"},
		"standard": {"mention": "not_permitted", "segment": "not_permitted", "deep": "not_permitted", "": "not_permitted"},
	}
	for _, depth := range []string{"auto", "brief", "standard", "deep"} {
		for _, class := range []string{"thin", "normal", "rich"} {
			for _, weight := range []string{"mention", "segment", "deep", ""} {
				t.Run(depth+"/"+class+"/"+weight, func(t *testing.T) {
					var judgment *domain.StoryJudgment
					if weight != "" {
						judgment = &domain.StoryJudgment{Fit: true, Weight: weight}
					}
					station := planStation(depth)
					plan := planStory(planInput{Channel: station, Sources: planEvidence(class), Judgment: judgment})
					wantLong := "not_permitted"
					if class == "rich" {
						wantLong = longForm[depth][weight]
					}
					if plan.Depth != depth || plan.Weight != weight || string(plan.Evidence) != class || plan.LongForm != wantLong {
						t.Fatalf("plan=%+v; want depth %s, weight %s, evidence %s, long %s", plan, depth, weight, class, wantLong)
					}

					if !strings.Contains(plan.guidance(station), "Station depth: "+depthLabel(depth)+":") {
						t.Fatal("judge erased the station depth")
					}
					if judgment != nil && judgment.Weight != weight {
						t.Fatal("plan changed judge judgment")
					}
				})
			}
		}
	}
}
func TestPlanStoryCeilingsAndDeveloperBrake(t *testing.T) {
	for _, tc := range []struct {
		words, want int
		cap         string
	}{{60, 120, "evidence"}, {400, 800, "evidence"}, {5000, limits.ScriptWordCeiling, "safety"}} {
		plan := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{{Excerpt: evidenceWords(tc.words)}}})
		if plan.MaxWords != tc.want || plan.Cap != tc.cap {
			t.Fatalf("%d words: %+v", tc.words, plan)
		}
	}
	station := planStation("deep")
	plan := planStory(planInput{Channel: station, Sources: planEvidence("rich"), Judgment: &domain.StoryJudgment{Fit: true, Weight: "deep"}, DeveloperShort: true})
	if plan.MaxWords != limits.DeveloperShortWords || plan.Cap != "developer" || plan.Depth != "brief" || plan.Weight != "deep" || plan.LongForm != "not_permitted" || station.CurationSettings().PreferredDepth != "deep" {
		t.Fatal(plan)
	}
	thin := planStory(planInput{Channel: station, Sources: planEvidence("thin"), DeveloperShort: true})
	if thin.MaxWords != limits.EvidenceFloorWords || thin.Cap != "evidence" {
		t.Fatal("developer cap raised evidence floor", thin)
	}
}
func TestWritingFormatsPreservesSelectionAndFiltersQuickTake(t *testing.T) {
	for _, tc := range []struct {
		allowed, want []string
	}{
		{[]string{domain.FormatDiscussion}, []string{domain.FormatDiscussion}},
		{[]string{domain.FormatCritique, domain.FormatExplainer}, []string{domain.FormatCritique, domain.FormatExplainer}},
		{[]string{domain.FormatQuickTake, domain.FormatExplainer, domain.FormatDiscussion}, []string{domain.FormatExplainer, domain.FormatDiscussion}},
		{[]string{domain.FormatQuickTake}, []string{domain.FormatDiscussion}},
		{nil, []string{domain.FormatDiscussion}},
	} {
		station := planStation("auto")
		station.Curation.AllowedFormats = tc.allowed
		plan := planStory(planInput{Channel: station, Sources: planEvidence("rich"), CompleteExplanation: true})
		channel := plan.writingChannel(station)
		if !reflect.DeepEqual(channel.CurationSettings().AllowedFormats, tc.want) {
			t.Fatalf("allowed %v: got %v, want %v", tc.allowed, channel.CurationSettings().AllowedFormats, tc.want)
		}
		if !reflect.DeepEqual(station.Curation.AllowedFormats, tc.allowed) {
			t.Fatal("writing changed the stored format selection")
		}
	}
}
func TestRepeatedOrFailedEvidenceCannotBuyRoom(t *testing.T) {
	text := evidenceWords(200)
	report := domain.Article{ID: "one", Excerpt: text, FullerEvidence: &domain.FullerEvidence{Status: "acquired", Text: text}}
	repeat := report
	repeat.Excerpt = strings.ToUpper(text) + "\n" + text
	single := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{report}})
	duplicated := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{report, repeat}})
	if !reflect.DeepEqual(single, duplicated) {
		t.Fatal("same reporting counted twice", single, duplicated)
	}
	repeat.ID = "two"
	repeat.FullerEvidence = &domain.FullerEvidence{Status: "fetch_failed", Text: evidenceWords(5000)}
	failed := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{report, repeat}})
	if failed.MaxWords != single.MaxWords || failed.CapturedSources != 1 {
		t.Fatal("failed capture bought writing room", failed)
	}
	repeat.FullerEvidence = &domain.FullerEvidence{Status: "in_feed", Text: "Different captured account."}
	if got := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{report, repeat}}); got.Evidence != evidenceRich || got.CapturedSources != 2 {
		t.Fatal("second captured source not recognized", got)
	}
}
func TestEvidenceClassBoundariesCountRunesAndUsableCaptures(t *testing.T) {
	for _, size := range []int{1499, 1500, 5999, 6000} {
		plan := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{{Excerpt: strings.Repeat("文", size)}}})
		want := evidenceNormal
		if size < 1500 {
			want = evidenceThin
		}
		if size >= 6000 {
			want = evidenceRich
		}
		if plan.Evidence != want || plan.EvidenceChars != size {
			t.Fatal(size, plan)
		}
	}
	for _, status := range []string{"acquired", "in_feed", "fetch_failed", "limit_reached"} {
		plan := planStory(planInput{Channel: planStation("auto"), Sources: []domain.Article{{FullerEvidence: &domain.FullerEvidence{Status: status, Text: "A small frozen account."}}}})
		want := evidenceThin
		if status == "acquired" || status == "in_feed" {
			want = evidenceNormal
		}
		if plan.Evidence != want {
			t.Fatal(status, plan)
		}
	}
}
func TestPlanStoryIgnoresDeprecatedTimeLimitsAndStoredNarrator(t *testing.T) {
	station := planStation("deep")
	station.Curation.NarratorHostID = station.Hosts[1].ID
	plan := planStory(planInput{Channel: station, Sources: planEvidence("rich")})
	station.Curation.MaxSegmentSeconds = 60
	station.Curation.LongFormSeconds = 900
	if changed := planStory(planInput{Channel: station, Sources: planEvidence("rich")}); !reflect.DeepEqual(changed, plan) {
		t.Fatal("old time limits still drive length")
	}
	if writing := plan.writingChannel(station); writing.CurationSettings().NarratorHostID != station.Hosts[1].ID || station.Curation.NarratorHostID != station.Hosts[1].ID {
		t.Fatal("writing lost or changed the stored narrator")
	}
	for _, id := range []string{"stale", ""} {
		station.Curation.NarratorHostID = id
		if changed := planStory(planInput{Channel: station, Sources: planEvidence("rich")}); !reflect.DeepEqual(changed, plan) {
			t.Fatal("stored narrator changed the length plan")
		}
	}
}
