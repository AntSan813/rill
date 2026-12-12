package store

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"fmt"
	"time"
)

func (s *Store) ensureStorylineSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS frame_targets(id TEXT PRIMARY KEY,station_id TEXT NOT NULL REFERENCES channels(id),frame_id TEXT NOT NULL REFERENCES stories(id),sequence INTEGER NOT NULL,data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS frame_current(station_id TEXT NOT NULL REFERENCES channels(id),frame_id TEXT NOT NULL REFERENCES stories(id),target_id TEXT NOT NULL REFERENCES frame_targets(id),PRIMARY KEY(station_id,frame_id));
CREATE TABLE IF NOT EXISTS frame_variants(id TEXT PRIMARY KEY,target_id TEXT NOT NULL REFERENCES frame_targets(id),preparation_id TEXT NOT NULL UNIQUE,segment_id TEXT NOT NULL UNIQUE REFERENCES segments(id),data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS frame_assessments(id TEXT PRIMARY KEY,station_id TEXT NOT NULL REFERENCES channels(id),state TEXT NOT NULL);`)
	return err
}
func (s *Store) FrameTargets(ctx context.Context, station string) ([]domain.FrameTarget, error) {
	return many[domain.FrameTarget](ctx, s.db, `SELECT frame_targets.data FROM frame_current JOIN frame_targets ON frame_targets.id=frame_current.target_id WHERE frame_current.station_id=? ORDER BY frame_current.frame_id`, station)
}
func (s *Store) FrameTargetHistory(ctx context.Context, station, frame string) ([]domain.FrameTarget, error) {
	return many[domain.FrameTarget](ctx, s.db, `SELECT data FROM frame_targets WHERE station_id=? AND frame_id=? ORDER BY sequence DESC,id LIMIT 7`, station, frame)
}
func (s *Store) FrameVariant(ctx context.Context, preparationID string) (domain.FrameVariant, error) {
	return one[domain.FrameVariant](s.db.QueryRowContext(ctx, `SELECT data FROM frame_variants WHERE preparation_id=?`, preparationID))
}
func (s *Store) FrameVariantForSegment(ctx context.Context, segment string) (domain.FrameVariant, error) {
	return one[domain.FrameVariant](s.db.QueryRowContext(ctx, `SELECT data FROM frame_variants WHERE segment_id=?`, segment))
}
func (s *Store) FrameVariants(ctx context.Context, targetID string) ([]domain.FrameVariant, error) {
	return many[domain.FrameVariant](ctx, s.db, `SELECT data FROM frame_variants WHERE target_id=? ORDER BY id`, targetID)
}
func (s *Store) ClaimFrameAssessment(ctx context.Context, station, id string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO frame_assessments(id,station_id,state)
VALUES(?,?,json_object('usage_after',(SELECT coalesce(max(id),0) FROM usage_events)))`, id, station)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// A later pacing refusal cannot erase an earlier dispatch in the same call.
// Legacy claims have no ledger watermark and must remain retained.
func (s *Store) ReleaseUnchargedFrameAssessment(ctx context.Context, id, station, story string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM frame_assessments WHERE id=? AND station_id=?
AND CASE WHEN json_valid(state) THEN json_extract(state,'$.usage_after') IS NOT NULL
AND NOT EXISTS(SELECT 1 FROM usage_events u WHERE u.id>json_extract(frame_assessments.state,'$.usage_after')
AND u.station_id=? AND json_extract(u.data,'$.resource_id')=? AND json_extract(u.data,'$.stage')='story_frame')
ELSE 0 END`, id, station, station, story)
	return err
}

// ApproveFrameTarget checks exact current event revisions and permissions in
// the committing transaction. It does not publish, remap hearing or call providers.
func (s *Store) ApproveFrameTarget(ctx context.Context, next domain.FrameTarget, material bool, settingsVersion int, actor string, admin bool, now time.Time) (domain.FrameTarget, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return next, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, next.Frame.StationID, actor, admin, false)
	if err != nil {
		return next, err
	}
	if channel.ManualPublication() && !(channel.OwnerID == actor || (admin && channel.OwnerID == "")) {
		return next, ErrNotFound
	}
	if channel.SettingsVersion != settingsVersion || channel.AgentSessionStation() {
		return next, ErrConflict
	}
	// Listeners may request automatic production for accessible stations; manual
	// grouping is owner-only. creatorStation already applies the ownership gate.
	members := []domain.Story{}
	for _, m := range next.Frame.Members {
		story, err := one[domain.Story](tx.QueryRowContext(ctx, `SELECT data FROM stories WHERE id=?`, m.StoryID))
		if err != nil {
			return next, err
		}
		if !domain.ReportingUsable(story, channel.OwnerID) || story.AcquisitionScope != next.Frame.AcquisitionScope || story.Version != m.EvidenceRevision || story.Development() != m.Development {
			return next, ErrConflict
		}
		members = append(members, story)
	}
	scoped, err := scopeStories(ctx, tx, channel, members)
	if err != nil {
		return next, err
	}
	allowed := map[string]domain.Article{}
	for _, story := range scoped {
		for _, report := range story.Sources {
			allowed[report.ID] = report
		}
	}
	for i, m := range next.Frame.Members {
		for _, id := range m.ReportIDs {
			report, ok := allowed[id]
			if !ok {
				return next, ErrConflict
			}
			var revision int
			if err = tx.QueryRowContext(ctx, "SELECT coalesce(max(version),0) FROM report_versions WHERE report_id=?", id).Scan(&revision); err != nil {
				return next, err
			}
			if revision < 1 {
				return next, ErrConflict
			}
			next.Frame.Members[i].ReportRevisions = append(next.Frame.Members[i].ReportRevisions, domain.FrameReportRevision{ReportID: id, Revision: revision, EvidenceHash: domain.JSONHash(report.StableEvidence())})
		}
	}
	for _, report := range next.Story.Sources {
		live, ok := allowed[report.ID]
		if !ok || domain.JSONHash(live.StableEvidence()) != domain.JSONHash(report.StableEvidence()) {
			return next, ErrConflict
		}
	}
	if len(next.Story.Sources) == 0 {
		return next, ErrConflict
	}
	prior, err := one[domain.FrameTarget](tx.QueryRowContext(ctx, `SELECT frame_targets.data FROM frame_current JOIN frame_targets ON frame_targets.id=frame_current.target_id WHERE frame_current.station_id=? AND frame_current.frame_id=?`, channel.ID, next.Frame.ID))
	var previous *domain.FrameTarget
	if err == nil {
		previous = &prior
	} else if !errors.Is(err, ErrNotFound) {
		return next, err
	}
	if previous != nil && previous.EvidenceHash == next.EvidenceHash {
		material = false
	}
	next, err = domain.ApproveFrameDevelopment(previous, next, material, now)
	if err != nil {
		return next, err
	}
	if previous != nil && !material {
		return prior, nil
	}
	if _, err = validateFrameContext(ctx, tx, channel, next.Frame.ID, next.Sequence, next.ContextTargetIDs); err != nil {
		return next, err
	}
	next.Story.ID = next.Frame.ID
	next.Story.Origin = domain.OriginFrame
	next.Story.ChannelID = channel.ID
	next.Story.AcquisitionScope = next.Frame.AcquisitionScope
	next.Story.DevelopmentVersion = next.Sequence
	next.Story.Version = 1
	next.Story.FirstSeen = next.ApprovedAt
	next.Story.LatestPublishedAt = next.FirstEligibleAt
	var version int
	err = tx.QueryRowContext(ctx, `SELECT coalesce(max(version),0) FROM story_versions WHERE story_id=?`, next.Frame.ID).Scan(&version)
	if err != nil {
		return next, err
	}
	next.Story.Version = version + 1
	next.Story.UpdatedAt = now.UTC()
	if previous != nil && previous.ID() == next.ID() {
		return prior, nil
	}
	if err = saveStory(ctx, tx, next.Story); err != nil {
		return next, err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return next, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO frame_targets(id,station_id,frame_id,sequence,data) VALUES(?,?,?,?,?)`, next.ID(), channel.ID, next.Frame.ID, next.Sequence, data); err != nil {
		return next, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO frame_current(station_id,frame_id,target_id) VALUES(?,?,?) ON CONFLICT(station_id,frame_id) DO UPDATE SET target_id=excluded.target_id`, channel.ID, next.Frame.ID, next.ID()); err != nil {
		return next, err
	}
	return next, tx.Commit()
}

// SaveFrameVariant freezes a reviewed script pin. Baseline proof is checked
// against actual immutable prior full variants, never the listener assertion.
func (s *Store) SaveFrameVariant(ctx context.Context, variant domain.FrameVariant, show domain.Show, segments []domain.Segment, settingsVersion int, actor string, admin bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, show.ChannelID, actor, admin, false)
	if err != nil {
		return err
	}
	if channel.SettingsVersion != settingsVersion {
		return ErrConflict
	}
	target, err := one[domain.FrameTarget](tx.QueryRowContext(ctx, `SELECT data FROM frame_targets WHERE id=? AND station_id=?`, variant.TargetID, channel.ID))
	if err != nil {
		return err
	}
	var currentID string
	if err = tx.QueryRowContext(ctx, `SELECT target_id FROM frame_current WHERE station_id=? AND frame_id=?`, channel.ID, target.Frame.ID).Scan(&currentID); err != nil {
		return err
	}
	if currentID != target.ID() {
		return ErrConflict
	}
	if err = validateFrameEvidence(ctx, tx, channel, target); err != nil {
		return err
	}
	if err = variant.Explanation.Validate(target); err != nil {
		return err
	}
	contextCoverage, err := validateFrameContext(ctx, tx, channel, target.Frame.ID, target.Sequence, variant.ContextTargetIDs)
	if err != nil {
		return err
	}
	for _, baseline := range variant.Explanation.Baselines {
		if !contextCoverage[baseline.Coverage.ID()] {
			return ErrConflict
		}
		variants, err := many[domain.FrameVariant](ctx, tx, `SELECT frame_variants.data FROM frame_variants JOIN frame_targets ON frame_targets.id=frame_variants.target_id WHERE frame_targets.station_id=? AND frame_targets.frame_id=? AND frame_targets.sequence=?`, channel.ID, target.Frame.ID, baseline.Sequence)
		if err != nil {
			return err
		}
		proved := false
		for _, old := range variants {
			if old.Explanation.Kind != domain.ExplanationFull {
				continue
			}
			prior, err := one[domain.FrameTarget](tx.QueryRowContext(ctx, `SELECT data FROM frame_targets WHERE id=?`, old.TargetID))
			if err != nil {
				return err
			}
			if prior.Coverage == baseline.Coverage && pointsSubset(old.Explanation.DeliveredPoints, baseline.ProvedPoints) {
				proved = true
				break
			}
		}
		if !proved {
			return fmt.Errorf("follow-up baseline lacks an immutable full explanation")
		}
	}
	if len(show.Items) != 1 || show.Items[0].Coverage == nil || show.Items[0].Coverage.Coverage != target.Coverage || show.Items[0].SegmentID != variant.SegmentID {
		return ErrCompletionInvalid
	}
	if err = insertPublicationManifest(ctx, tx, show, segments); err != nil {
		return err
	}
	data, err := json.Marshal(variant)
	if err != nil {
		return err
	}
	existing, err := one[domain.FrameVariant](tx.QueryRowContext(ctx, `SELECT data FROM frame_variants WHERE preparation_id=?`, variant.PreparationID))
	if err == nil {
		if domain.JSONHash(existing) != domain.JSONHash(variant) {
			return ErrConflict
		}
		return tx.Commit()
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO frame_variants(id,target_id,preparation_id,segment_id,data) VALUES(?,?,?,?,?)`, variant.ID, variant.TargetID, variant.PreparationID, variant.SegmentID, data); err != nil {
		return err
	}
	return tx.Commit()
}
func pointsSubset(have, need []string) bool {
	set := map[string]bool{}
	for _, p := range have {
		set[p] = true
	}
	for _, p := range need {
		if !set[p] {
			return false
		}
	}
	return true
}

func validateFrameContext(ctx context.Context, q querier, channel domain.Channel, frameID string, before int, ids []string) (map[string]bool, error) {
	if len(ids) > 6 {
		return nil, ErrConflict
	}
	coverage := map[string]bool{}
	for _, id := range ids {
		prior, err := one[domain.FrameTarget](q.QueryRowContext(ctx, `SELECT data FROM frame_targets WHERE id=? AND station_id=? AND frame_id=? AND sequence<?`, id, channel.ID, frameID, before))
		if err != nil {
			return nil, err
		}
		if err = validateFrozenFrameReports(ctx, q, channel, prior); err != nil {
			return nil, err
		}
		coverage[prior.Coverage.ID()] = true
	}
	return coverage, nil
}

func validateFrameEvidence(ctx context.Context, q querier, channel domain.Channel, target domain.FrameTarget) error {
	members := []domain.Story{}
	for _, m := range target.Frame.Members {
		story, err := one[domain.Story](q.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", m.StoryID))
		if err != nil {
			return err
		}
		if story.Development() != m.Development {
			return ErrConflict
		}
		members = append(members, story)
	}
	scoped, err := scopeStories(ctx, q, channel, members)
	if err != nil {
		return err
	}
	allowed := map[string]domain.Article{}
	for _, story := range scoped {
		for _, report := range story.Sources {
			allowed[report.ID] = report
		}
	}
	for _, report := range target.Story.Sources {
		if _, ok := allowed[report.ID]; !ok {
			return ErrConflict
		}
	}
	// Enrichment can change live bytes without changing the development. The
	// approved target remains immutable; production uses its permitted snapshot.
	return validateFrozenFrameReports(ctx, q, channel, target)
}

func validateFrozenFrameReports(ctx context.Context, q querier, channel domain.Channel, target domain.FrameTarget) error {
	snapshot := target.Story
	snapshot.Origin, snapshot.ChannelID = "", ""
	scoped, err := scopeStories(ctx, q, channel, []domain.Story{snapshot})
	if err != nil {
		return err
	}
	if len(scoped) != 1 || domain.JSONHash(scoped[0].Sources) != domain.JSONHash(snapshot.Sources) {
		return ErrConflict
	}
	proven := map[string]string{}
	for _, member := range target.Frame.Members {
		for _, revision := range member.ReportRevisions {
			if revision.Revision < 1 {
				return ErrConflict
			}
			proven[revision.ReportID] = revision.EvidenceHash
		}
	}
	for _, report := range snapshot.Sources {
		if proven[report.ID] != domain.JSONHash(report.StableEvidence()) {
			return ErrConflict
		}
	}
	return nil
}
func frameSegmentPrerequisite(ctx context.Context, q querier, station, segment, listener string) (bool, error) {
	if auth.IsOperator(ctx) {
		listener = ""
	}
	v, err := one[domain.FrameVariant](q.QueryRowContext(ctx, "SELECT data FROM frame_variants WHERE segment_id=?", segment))
	if errors.Is(err, ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if v.Explanation.Kind != domain.ExplanationFollowUp {
		return true, nil
	}
	for _, baseline := range v.Explanation.Baselines {
		var count int
		err = q.QueryRowContext(ctx, "SELECT count(*) FROM listener_completion_facts WHERE listener_id=? AND station_id=? AND coverage_id=?", listener, station, baseline.Coverage.ID()).Scan(&count)
		if err != nil {
			return false, err
		}
		if count > 0 {
			return true, nil
		}
	}
	return false, nil
}

// CheckFrameProduction is a read-only dispatch guard. Result persistence checks
// the same current settings/access again inside its committing transaction.
func (s *Store) CheckFrameProduction(ctx context.Context, station string, settingsVersion int, actor string, admin bool) error {
	if principal, ok := auth.FromContext(ctx); ok && !auth.IsOperator(ctx) {
		account, err := s.Account(ctx, principal.AccountID)
		if err != nil {
			return err
		}
		if !account.Active || account.ListenerID != actor {
			return ErrNotFound
		}
	}
	channel, err := creatorStation(ctx, s.db, station, actor, admin, false)
	if err != nil {
		return err
	}
	if channel.SettingsVersion != settingsVersion || channel.AgentSessionStation() || channel.ManualPublication() {
		return ErrConflict
	}
	return nil
}
