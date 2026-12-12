package editorial

import (
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestChannelClonePreservesStoredCurationAndIsolatesSlices(t *testing.T) {
	channel := domain.DefaultChannel()
	policy := domain.CurationSettings{StoriesPerShow: 5, MaxAgeHours: 24, Diversity: "balanced", Sources: []domain.SourcePreference{{Publisher: "Example", Weight: 1}}, AllowedFormats: []string{domain.FormatDiscussion}}
	channel.Curation = &policy
	clone := cloneChannel(channel)
	if clone.Curation.MaxSegmentSeconds != 0 || clone.Curation.LongFormSeconds != 0 || clone.Curation.PreferredDepth != "" {
		t.Fatal("clone synthesized legacy settings", clone.Curation)
	}
	clone.Curation.Sources[0].Publisher = "Changed"
	clone.Curation.AllowedFormats[0] = domain.FormatCritique
	if channel.Curation.Sources[0].Publisher != "Example" || channel.Curation.AllowedFormats[0] != domain.FormatDiscussion {
		t.Fatal("clone shares mutable curation slices")
	}
}
