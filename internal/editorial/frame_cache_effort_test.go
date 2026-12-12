package editorial_test

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestFrameAssessmentCacheEffortPreservesDefaultAndSeparatesExplicitValues(t *testing.T) {
	db, p := setup(t)
	importAll(t, db, source("frame-cache", "Atlas publishes specified misuse safeguards"))
	stories, err := db.Stories(context.Background())
	if err != nil || len(stories) != 1 {
		t.Fatal("frame cache fixture", stories, err)
	}
	writer := &frameAssessmentFixture{uncertain: true}
	for _, step := range []struct {
		effort string
		calls  int
	}{{"", 1}, {"default", 1}, {"low", 2}, {"low", 2}, {"high", 3}, {"", 3}} {
		ctx := providers.WithSnapshot(context.Background(), providers.Snapshot{
			Text:    writer,
			Efforts: map[domain.AIRole]string{domain.RoleGrouping: step.effort},
		})
		if changed, err := p.AssessStoryline(ctx, stories[0].ID, "alice", false); err != nil || changed {
			t.Fatal("uncertain assessment unexpectedly changed a frame", changed, err)
		}
		if writer.calls != step.calls {
			t.Errorf("effort %q made %d calls; expected %d after cache reuse", step.effort, writer.calls, step.calls)
		}
	}
}
