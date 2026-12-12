package editorial

import (
	"github.com/AntSan813/rill/internal/domain"
	"strings"
	"testing"
)

func TestLengthPolicyKeepsStationDepthAgainstJudge(t *testing.T) {
	station := domain.DefaultChannel()
	settings := station.CurationSettings()
	settings.PreferredDepth = "brief"
	station.Curation = &settings
	sources := []domain.Article{{Excerpt: evidenceWords(800)}}
	got := planStory(planInput{Channel: station, Sources: sources, Judgment: &domain.StoryJudgment{Fit: true, Weight: "deep"}}).guidance(station)
	if !strings.Contains(got, "Brief") || !strings.Contains(got, "Station depth") {
		t.Fatalf("judge erased saved Brief depth: %s", got)
	}
}
