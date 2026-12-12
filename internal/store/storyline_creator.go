package store

import (
	"context"
	"encoding/json"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"fmt"
	"time"
)

// CreatorFrameDraft saves an explicit private authored grouping without
// generating dialogue, publishing, or granting heard coverage to references.
func (s *Store) CreatorFrameDraft(ctx context.Context, stationID, draftID, question string, storyIDs []string, settingsVersion int, actor string, admin bool, now time.Time) (domain.CreatorDraft, error) {
	var result domain.CreatorDraft
	if len(storyIDs) < 2 || len(storyIDs) > 6 || question == "" || len([]rune(question)) > 280 {
		return result, creatorValidation(fmt.Errorf("choose two to six stories and a bounded question"))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, stationID, actor, admin, true)
	if err != nil {
		return result, err
	}
	if channel.OwnerID != actor {
		return result, ErrNotFound
	}
	if !channel.ManualPublication() || channel.SourceMode == domain.SourcesOriginalOnly || channel.SettingsVersion != settingsVersion {
		return result, ErrConflict
	}
	if err = checkCreatorCredential(ctx, tx, channel.ID, plans.WriteScripts, now); err != nil {
		return result, err
	}
	members := []domain.Story{}
	seen := map[string]bool{}
	var scope string
	for i, id := range storyIDs {
		if seen[id] {
			return result, creatorValidation(fmt.Errorf("choose distinct stories"))
		}
		seen[id] = true
		story, err := one[domain.Story](tx.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", id))
		if err != nil {
			return result, err
		}
		if !domain.ReportingUsable(story, channel.OwnerID) {
			return result, ErrNotFound
		}
		if i == 0 {
			scope = story.AcquisitionScope
		} else if scope != story.AcquisitionScope {
			return result, creatorValidation(fmt.Errorf("group stories from one acquisition scope"))
		}
		members = append(members, story)
	}
	scoped, err := scopeStories(ctx, tx, channel, members)
	if err != nil {
		return result, err
	}
	if len(scoped) != len(members) {
		return result, ErrNotFound
	}
	// Authored grouping lives in the existing private original-draft path. Frozen
	// report evidence and member revisions are provenance, never fan-out coverage.
	result, err = createCreatorDraft(ctx, tx, domain.CreatorDraft{ID: draftID, StationID: stationID, Content: domain.CreatorContent{Title: question, Context: question, Turns: []domain.Turn{}, References: []domain.Reference{}}}, channel, actor, admin, now)
	if err != nil {
		return result, err
	}
	frame := domain.StoryFrame{ID: result.StoryID, StationID: channel.ID, AcquisitionScope: scope, Question: question}
	reports := map[string]bool{}
	for _, story := range scoped {
		member := domain.FrameMember{StoryID: story.ID, Development: story.Development(), EvidenceRevision: story.Version, AcquisitionScope: scope, Relationship: "creator-selected common question"}
		for _, report := range story.Sources {
			member.ReportIDs = append(member.ReportIDs, report.ID)
			var revision int
			if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(version),0) FROM report_versions WHERE report_id=?", report.ID).Scan(&revision); err != nil {
				return result, err
			}
			if revision < 1 {
				return result, ErrConflict
			}
			member.ReportRevisions = append(member.ReportRevisions, domain.FrameReportRevision{ReportID: report.ID, Revision: revision, EvidenceHash: domain.JSONHash(report.StableEvidence())})
			if !reports[report.ID] {
				reports[report.ID] = true
				result.Evidence = append(result.Evidence, report)
			}
		}
		frame.Members = append(frame.Members, member)
	}
	result.Group = &frame
	result.StorySnapshot.Sources = append([]domain.Article{}, result.Evidence...)
	result.SourceReview = "creator-grouped-unverified"
	raw, err := json.Marshal(result)
	if err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE creator_drafts SET data=? WHERE station_id=? AND id=?", raw, stationID, result.ID); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
