package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

var (
	ErrAgentSourceChanged  = errors.New("agent source changed")
	ErrAgentRequestChanged = errors.New("agent request id reused with different payload")
	ErrAgentEventChanged   = errors.New("agent event id reused with different payload")
	ErrAgentCredential     = errors.New("agent ingestion credential unavailable")
	ErrAgentPrivate        = errors.New("agent session evidence requires its original private station")
	ErrAgentInvalid        = errors.New("invalid normalized agent report")
	ErrAgentStationHasWork = errors.New("agent source opt-in requires an empty original station")
)

func (s *Store) ensureAgentStationSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS agent_station_integrations(
station_id TEXT PRIMARY KEY REFERENCES channels(id),owner_id TEXT NOT NULL,revision INTEGER NOT NULL,
require_account INTEGER NOT NULL CHECK(require_account IN (0,1)),credential_hash TEXT NOT NULL DEFAULT '',data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agent_station_batches(
station_id TEXT NOT NULL REFERENCES agent_station_integrations(station_id),request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL,received_at TEXT NOT NULL,data TEXT NOT NULL,PRIMARY KEY(station_id,request_id));
CREATE TABLE IF NOT EXISTS agent_work_items(
station_id TEXT NOT NULL REFERENCES agent_station_integrations(station_id),work_item_id TEXT NOT NULL,
story_id TEXT NOT NULL UNIQUE,current_event_id TEXT NOT NULL DEFAULT '',PRIMARY KEY(station_id,work_item_id));
CREATE TABLE IF NOT EXISTS agent_report_events(
station_id TEXT NOT NULL,event_id TEXT NOT NULL,work_item_id TEXT NOT NULL,development_id TEXT NOT NULL,
substantive_hash TEXT NOT NULL,development INTEGER NOT NULL,meaningful INTEGER NOT NULL CHECK(meaningful IN (0,1)),
report_id TEXT NOT NULL UNIQUE REFERENCES articles(id),payload_hash TEXT NOT NULL,data TEXT NOT NULL,
PRIMARY KEY(station_id,event_id),FOREIGN KEY(station_id,work_item_id) REFERENCES agent_work_items(station_id,work_item_id));
CREATE INDEX IF NOT EXISTS agent_work_development ON agent_report_events(station_id,work_item_id,development_id);`)
	return err
}

type agentIntegration struct {
	Source         domain.AgentSource
	OwnerID        string
	CredentialHash string
	RequireAccount bool
}

func agentSource(ctx context.Context, q querier, station string) (agentIntegration, error) {
	var value agentIntegration
	var raw []byte
	err := q.QueryRowContext(ctx, "SELECT owner_id,credential_hash,require_account,data FROM agent_station_integrations WHERE station_id=?", station).Scan(&value.OwnerID, &value.CredentialHash, &value.RequireAccount, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(raw, &value.Source)
	value.Source.CredentialConfigured = value.CredentialHash != ""
	return value, err
}

func agentOwnerCapability(ctx context.Context, q querier, owner string, requireAccount bool, now time.Time) error {
	if !requireAccount {
		return nil
	}
	var account string
	err := q.QueryRowContext(ctx, "SELECT id FROM accounts WHERE listener_id=? AND active=1", owner).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return usage.Denied("payer_unavailable")
	}
	if err != nil {
		return err
	}
	access, err := accountAccess(ctx, q, account, now)
	if err != nil {
		return err
	}
	if !access.Allows(plans.CreateSources) || !access.Allows(plans.NewProduction) {
		return usage.Denied("plan_required")
	}
	return nil
}

func activeAgentSource(ctx context.Context, q querier, channel domain.Channel, now time.Time) (agentIntegration, error) {
	integration, err := agentSource(ctx, q, channel.ID)
	if err != nil {
		return integration, err
	}
	if !channel.AgentSessionStation() || channel.ManualPublication() || channel.Visibility != "private" || channel.OwnerID == "system" || integration.OwnerID != channel.OwnerID {
		return integration, ErrAgentPrivate
	}
	if !integration.Source.Enabled || !integration.Source.CredentialConfigured {
		return integration, ErrAgentCredential
	}
	return integration, agentOwnerCapability(ctx, q, channel.OwnerID, integration.RequireAccount, now)
}

func (s *Store) AgentSource(ctx context.Context, station, actor string, admin bool) (domain.AgentSource, error) {
	channel, err := creatorStation(ctx, s.db, station, actor, admin, true)
	if err != nil {
		return domain.AgentSource{}, err
	}
	value, err := agentSource(ctx, s.db, station)
	if err == nil && value.OwnerID != channel.OwnerID {
		return domain.AgentSource{}, ErrAgentPrivate
	}
	return value.Source, err
}

// SaveAgentSource is the only opt-in path. Regular creator station creation
// keeps its existing manual defaults; the project identity is immutable.
func (s *Store) SaveAgentSource(ctx context.Context, station, actor string, admin, requireAccount bool, request domain.AgentSourceRequest, now time.Time) (domain.AgentSource, domain.Channel, error) {
	var value domain.AgentSource
	if request.ProjectID == "" || request.Harness != "codex" || request.Revision < 0 {
		return value, domain.Channel{}, ErrAgentInvalid
	}
	// Reuse the public batch identity validator without manufacturing a report.
	if err := (domain.AgentBatch{RequestID: "config", ProjectID: request.ProjectID, Harness: request.Harness, CollectedAt: now, Reports: []domain.AgentReport{}}).Validate(now); err != nil {
		return value, domain.Channel{}, fmt.Errorf("%w: %s", ErrAgentInvalid, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, domain.Channel{}, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, station, actor, admin, true)
	if err != nil {
		return value, channel, err
	}
	if channel.Visibility != "private" || channel.OwnerID == "system" {
		return value, channel, ErrAgentPrivate
	}
	if err = agentOwnerCapability(ctx, tx, channel.OwnerID, requireAccount, now); err != nil {
		return value, channel, err
	}
	if request.SettingsVersion != channel.SettingsVersion {
		return value, channel, ErrConflict
	}
	existing, readErr := agentSource(ctx, tx, station)
	credentialHash := ""
	if readErr == nil {
		value, credentialHash = existing.Source, existing.CredentialHash
		if existing.OwnerID != channel.OwnerID || value.Revision != request.Revision || value.ProjectID != request.ProjectID || value.Harness != request.Harness {
			return value, channel, ErrAgentSourceChanged
		}
		requireAccount = existing.RequireAccount || requireAccount
	} else if !errors.Is(readErr, ErrNotFound) {
		return value, channel, readErr
	} else if request.Revision != 0 {
		return value, channel, ErrAgentSourceChanged
	} else {
		if !channel.ManualPublication() || channel.SourceMode != domain.SourcesOriginalOnly {
			return value, channel, ErrAgentPrivate
		}
		var authored int
		if err = tx.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM creator_drafts WHERE station_id=?)+(SELECT count(*) FROM station_publications WHERE station_id=?)", station, station).Scan(&authored); err != nil {
			return value, channel, err
		}
		if authored != 0 {
			return value, channel, ErrAgentStationHasWork
		}
		value = domain.AgentSource{StationID: station, ProjectID: request.ProjectID, Harness: request.Harness, CreatedAt: now.UTC()}
	}
	value.Revision, value.Enabled, value.UpdatedAt = value.Revision+1, request.Enabled, now.UTC()
	value.CredentialConfigured = credentialHash != ""
	channel.SourceMode, channel.PublicationMode, channel.Visibility = domain.SourcesAgentSession, domain.PublicationAutomatic, "private"
	channel.SourceIDs, channel.TopicIDs, channel.Labels = []string{}, []string{}, []string{"Agent sessions"}
	channel.SettingsVersion, channel.UpdatedAt = channel.SettingsVersion+1, now.UTC()
	raw, err := json.Marshal(channel)
	if err != nil {
		return value, channel, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE channels SET version=?,data=? WHERE id=?", channel.SettingsVersion, raw, station); err != nil {
		return value, channel, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM channel_topics WHERE channel_id=?", station); err != nil {
		return value, channel, err
	}
	raw, err = json.Marshal(value)
	if err != nil {
		return value, channel, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO agent_station_integrations(station_id,owner_id,revision,require_account,credential_hash,data) VALUES(?,?,?,?,?,?)
ON CONFLICT(station_id) DO UPDATE SET revision=excluded.revision,require_account=excluded.require_account,data=excluded.data`, station, channel.OwnerID, value.Revision, requireAccount, credentialHash, raw); err != nil {
		return value, channel, err
	}
	return value, channel, tx.Commit()
}

// RotateAgentCredential stores only a SHA-256 hash and returns plaintext once.
// Revocation clears that same field and blocks new ingestion and production.
func (s *Store) RotateAgentCredential(ctx context.Context, station, actor string, admin bool, revision int, revoke bool, now time.Time) (domain.AgentSource, string, error) {
	var value domain.AgentSource
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, "", err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, station, actor, admin, true)
	if err != nil {
		return value, "", err
	}
	integration, err := agentSource(ctx, tx, station)
	if err != nil {
		return value, "", err
	}
	value = integration.Source
	if !channel.AgentSessionStation() || channel.Visibility != "private" || integration.OwnerID != channel.OwnerID {
		return value, "", ErrAgentPrivate
	}
	if value.Revision != revision {
		return value, "", ErrAgentSourceChanged
	}
	if !revoke {
		if err = agentOwnerCapability(ctx, tx, channel.OwnerID, integration.RequireAccount, now); err != nil {
			return value, "", err
		}
	}
	token, hash := "", ""
	if !revoke {
		var nonce [32]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			return value, "", err
		}
		token = "ffagent_" + base64.RawURLEncoding.EncodeToString(nonce[:])
		hash = domain.SHA256([]byte(token))
	}
	value.Revision, value.UpdatedAt = value.Revision+1, now.UTC()
	value.CredentialConfigured = hash != ""
	raw, err := json.Marshal(value)
	if err != nil {
		return value, "", err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE agent_station_integrations SET revision=?,credential_hash=?,data=? WHERE station_id=?", value.Revision, hash, raw, station); err != nil {
		return value, "", err
	}
	return value, token, tx.Commit()
}

func agentCredential(integration agentIntegration, token string) bool {
	if !strings.HasPrefix(token, "ffagent_") || len(token) > 100 || integration.CredentialHash == "" {
		return false
	}
	hash := domain.SHA256([]byte(token))
	return subtle.ConstantTimeCompare([]byte(hash), []byte(integration.CredentialHash)) == 1
}

// IngestAgentBatch commits events, exact source snapshots, story versions and
// the completed receipt together. No acquisition, model, worker or audio runs.
func (s *Store) IngestAgentBatch(ctx context.Context, station, token string, batch domain.AgentBatch, bodyHash string, now time.Time) (domain.AgentBatchReceipt, error) {
	receipt := domain.AgentBatchReceipt{}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return receipt, err
	}
	defer tx.Rollback()
	channel, err := one[domain.Channel](tx.QueryRowContext(ctx, "SELECT data FROM channels WHERE id=?", station))
	if err != nil {
		return receipt, ErrAgentCredential
	}
	integration, err := agentSource(ctx, tx, station)
	if err != nil {
		return receipt, ErrAgentCredential
	}
	if !agentCredential(integration, token) {
		return receipt, ErrAgentCredential
	}
	if _, err = activeAgentSource(ctx, tx, channel, now); err != nil {
		return receipt, err
	}
	if integration.Source.ProjectID != batch.ProjectID || integration.Source.Harness != batch.Harness {
		return receipt, ErrAgentPrivate
	}
	var previousHash string
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT payload_hash,data FROM agent_station_batches WHERE station_id=? AND request_id=?", station, batch.RequestID).Scan(&previousHash, &raw)
	if err == nil {
		if previousHash != bodyHash {
			return receipt, ErrAgentRequestChanged
		}
		err = json.Unmarshal(raw, &receipt)
		return receipt, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, err
	}
	if err = batch.Validate(now); err != nil {
		return receipt, fmt.Errorf("%w: %s", ErrAgentInvalid, err)
	}
	receipt = domain.AgentBatchReceipt{StationID: station, ProjectID: batch.ProjectID, Harness: batch.Harness, RequestID: batch.RequestID, RequestPayloadHash: bodyHash, ReceivedAt: now.UTC(), Events: []domain.AgentEventReceipt{}}
	for _, report := range batch.Reports {
		report.EventTime = report.EventTime.UTC()
		value, err := ingestAgentReport(ctx, tx, channel, batch.ProjectID, report, now)
		if err != nil {
			return domain.AgentBatchReceipt{}, err
		}
		receipt.Events = append(receipt.Events, value)
	}
	integration.Source.LastReceivedAt = now.UTC()
	if batch.CollectedAt.After(integration.Source.LastCollectedAt) {
		integration.Source.LastCollectedAt = batch.CollectedAt.UTC()
	}
	raw, err = json.Marshal(integration.Source)
	if err != nil {
		return receipt, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE agent_station_integrations SET data=? WHERE station_id=?", raw, station); err != nil {
		return receipt, err
	}
	raw, err = json.Marshal(receipt)
	if err != nil {
		return receipt, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO agent_station_batches(station_id,request_id,payload_hash,received_at,data) VALUES(?,?,?,?,?)", station, batch.RequestID, bodyHash, now.UTC().Format(sqlTimeLayout), raw); err != nil {
		return receipt, err
	}
	return receipt, tx.Commit()
}

func ingestAgentReport(ctx context.Context, tx *sql.Tx, channel domain.Channel, project string, report domain.AgentReport, now time.Time) (domain.AgentEventReceipt, error) {
	hash := domain.AgentReportHash(report)
	existing, err := one[domain.AgentReportRecord](tx.QueryRowContext(ctx, "SELECT data FROM agent_report_events WHERE station_id=? AND event_id=?", channel.ID, report.EventID))
	if err == nil {
		if existing.PayloadHash != hash {
			return domain.AgentEventReceipt{}, ErrAgentEventChanged
		}
		value := existing.AgentEventReceipt
		value.Status = "duplicate"
		return value, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return domain.AgentEventReceipt{}, err
	}
	storyID := domain.Hash("agent-story-v1", channel.ID, project, report.WorkItemID)
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO agent_work_items(station_id,work_item_id,story_id) VALUES(?,?,?)", channel.ID, report.WorkItemID, storyID); err != nil {
		return domain.AgentEventReceipt{}, err
	}
	story, storyErr := one[domain.Story](tx.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", storyID))
	if storyErr != nil && !errors.Is(storyErr, ErrNotFound) {
		return domain.AgentEventReceipt{}, storyErr
	}
	materialHash := domain.AgentMaterialHash(report)
	var seenDevelopment int
	if report.DevelopmentID != "" {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM agent_report_events WHERE station_id=? AND work_item_id=? AND development_id=? AND json_extract(data,'$.report.material')=1", channel.ID, report.WorkItemID, report.DevelopmentID).Scan(&seenDevelopment); err != nil {
			return domain.AgentEventReceipt{}, err
		}
	}
	var currentHash sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT events.substantive_hash FROM agent_work_items work LEFT JOIN agent_report_events events
ON events.station_id=work.station_id AND events.event_id=work.current_event_id WHERE work.station_id=? AND work.work_item_id=?`, channel.ID, report.WorkItemID).Scan(&currentHash)
	if err != nil {
		return domain.AgentEventReceipt{}, err
	}
	meaningful := report.Material && seenDevelopment == 0 && (!currentHash.Valid || materialHash != currentHash.String) && (storyErr != nil || !report.EventTime.Before(story.LatestPublishedAt))
	article := agentArticle(channel, project, report, now)
	raw, err := json.Marshal(article)
	if err != nil {
		return domain.AgentEventReceipt{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO articles(id,acquisition_scope,url,data) VALUES(?,?,?,?)", article.ID, article.AcquisitionScope, article.URL, raw); err != nil {
		return domain.AgentEventReceipt{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO report_versions(report_id,version,data) VALUES(?,1,?)", article.ID, raw); err != nil {
		return domain.AgentEventReceipt{}, err
	}
	if meaningful {
		if errors.Is(storyErr, ErrNotFound) {
			story = domain.Story{ID: storyID, Origin: domain.OriginAgentSession, ChannelID: channel.ID, AcquisitionScope: channel.OwnerID, FirstSeen: now.UTC(), Importance: .5, Labels: []string{"Agent sessions"}, Sources: []domain.Article{}}
		}
		story.Version++
		story.DevelopmentVersion++
		story.Title, story.Summary = report.WorkItemTitle, report.Summary
		story.ChangeKind, story.ChangeReason = "development", "Reviewed producer declaration; explicit material equality baseline"
		story.UpdatedAt = now.UTC()
		// Preserve the claim's date. A later receipt is not a new event date.
		story.LatestPublishedAt = report.EventTime
		story.Sources = append(story.Sources, article)
		if len(story.Sources) > domain.AgentStoryEvidenceLimit {
			story.Sources = append([]domain.Article{}, story.Sources[len(story.Sources)-domain.AgentStoryEvidenceLimit:]...)
		}
		if err = saveStory(ctx, tx, story); err != nil {
			return domain.AgentEventReceipt{}, err
		}
		kind := "story_development"
		if errors.Is(storyErr, ErrNotFound) {
			kind = "story_created"
		}
		if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now.UTC(), Kind: kind, StoryID: story.ID, ReportID: article.ID, Message: "Private work-item material state advanced under the reviewed producer declaration"}); err != nil {
			return domain.AgentEventReceipt{}, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE agent_work_items SET current_event_id=? WHERE station_id=? AND work_item_id=?", report.EventID, channel.ID, report.WorkItemID); err != nil {
			return domain.AgentEventReceipt{}, err
		}
	}
	if meaningful || storyErr == nil {
		if _, err = tx.ExecContext(ctx, "INSERT INTO story_reports(report_id,story_id) VALUES(?,?)", article.ID, storyID); err != nil {
			return domain.AgentEventReceipt{}, err
		}
	}
	status := "evidence_only"
	if meaningful {
		status = "accepted"
	}
	value := domain.AgentEventReceipt{EventID: report.EventID, PayloadHash: hash, ReportID: article.ID, StoryID: storyID, Development: story.DevelopmentVersion, Status: status}
	record := domain.AgentReportRecord{AgentEventReceipt: value, Report: report, ReceivedAt: now.UTC()}
	raw, err = json.Marshal(record)
	if err != nil {
		return value, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO agent_report_events(station_id,event_id,work_item_id,development_id,substantive_hash,development,meaningful,report_id,payload_hash,data) VALUES(?,?,?,?,?,?,?,?,?,?)`, channel.ID, report.EventID, report.WorkItemID, report.DevelopmentID, materialHash, story.DevelopmentVersion, meaningful, article.ID, hash, raw); err != nil {
		return value, err
	}
	return value, nil
}

func agentArticle(channel domain.Channel, project string, report domain.AgentReport, now time.Time) domain.Article {
	var text strings.Builder
	fmt.Fprintf(&text, "Private project %s; work item %s. Supplied event time %s.\nClassification: %s; status: %s.\n", project, report.WorkItemID, report.EventTime.Format(time.RFC3339Nano), report.Kind, report.Status)
	fmt.Fprintf(&text, "Agent/collector attribution: %s. Agent assertions are claims; this service has not independently verified the work.\nSummary: %s\nSelected excerpt: %s\n", report.Actor, report.Summary, report.Excerpt)
	for _, evidence := range report.Evidence {
		if evidence.Kind == "observed_check" {
			fmt.Fprintf(&text, "Collector-observed check receipt %s: command %q; exit_code %d; scope %s. This supports only that supplied check, not overall completion or deployment.\n", evidence.Locator, evidence.Check, *evidence.ExitCode, evidence.Scope)
		} else {
			fmt.Fprintf(&text, "Agent claim evidence: %s.\n", evidence.Locator)
		}
	}
	return domain.Article{ID: domain.Hash("agent-report-v1", channel.ID, project, report.EventID), AcquisitionScope: channel.OwnerID, URL: "/v1/channels/" + channel.ID + "/agent-reports/" + report.EventID, Publisher: "Codex · " + report.Actor, Title: report.WorkItemTitle, Excerpt: text.String(), PublishedAt: report.EventTime.UTC(), RetrievedAt: now.UTC(), Labels: []string{"Agent sessions"}}
}

func (s *Store) AgentReports(ctx context.Context, station, actor string, admin bool) ([]domain.AgentReportRecord, error) {
	if _, err := s.AgentSource(ctx, station, actor, admin); err != nil {
		return nil, err
	}
	return many[domain.AgentReportRecord](ctx, s.db, "SELECT data FROM agent_report_events WHERE station_id=? ORDER BY rowid DESC LIMIT 100", station)
}

func (s *Store) AgentReport(ctx context.Context, station, event, actor string, admin bool) (domain.AgentReportRecord, error) {
	if _, err := s.AgentSource(ctx, station, actor, admin); err != nil {
		return domain.AgentReportRecord{}, err
	}
	return one[domain.AgentReportRecord](s.db.QueryRowContext(ctx, "SELECT data FROM agent_report_events WHERE station_id=? AND event_id=?", station, event))
}

func (s *Store) AgentSourceHealth(ctx context.Context, channel domain.Channel, now time.Time) (domain.AgentSource, error) {
	integration, err := agentSource(ctx, s.db, channel.ID)
	if err != nil {
		return integration.Source, err
	}
	if channel.Visibility != "private" || integration.OwnerID != channel.OwnerID {
		return domain.AgentSource{}, ErrAgentPrivate
	}
	return integration.Source, nil
}

func (s *Store) ScopeAgentStories(ctx context.Context, channel domain.Channel, values []domain.Story, now time.Time) ([]domain.Story, error) {
	live, err := s.Channel(ctx, channel.ID)
	if err != nil {
		return nil, err
	}
	if live.OwnerID != channel.OwnerID {
		return []domain.Story{}, nil
	}
	integration, err := agentSource(ctx, s.db, live.ID)
	if errors.Is(err, ErrNotFound) {
		return []domain.Story{}, nil
	}
	if err != nil {
		return nil, err
	}
	if integration.OwnerID != live.OwnerID {
		return []domain.Story{}, nil
	}
	result := []domain.Story{}
	for _, story := range values {
		if domain.ReportingUsableForChannel(story, live) {
			result = append(result, story)
		}
	}
	return result, nil
}

func (s *Store) AgentProductionCheck(ctx context.Context, station string, now time.Time) error {
	channel, err := s.Channel(ctx, station)
	if err != nil {
		return err
	}
	return agentProductionCheck(ctx, s.db, channel, now)
}

func agentProductionCheck(ctx context.Context, q querier, channel domain.Channel, now time.Time) error {
	_, err := activeAgentSource(ctx, q, channel, now)
	if errors.Is(err, ErrAgentCredential) || errors.Is(err, ErrAgentPrivate) || errors.Is(err, ErrNotFound) {
		return &usage.AdmissionError{Code: "agent_source_inactive", Message: "The private agent source is inactive. Existing authorized recordings remain available."}
	}
	return err
}

func validateAgentPublication(ctx context.Context, q querier, show domain.Show, now time.Time) error {
	channel, err := one[domain.Channel](q.QueryRowContext(ctx, "SELECT data FROM channels WHERE id=?", show.ChannelID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	needsProduction := false
	for _, item := range show.Items {
		segment, readErr := one[domain.Segment](q.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", item.SegmentID))
		if errors.Is(readErr, ErrNotFound) {
			continue
		}
		if readErr != nil {
			return readErr
		}
		story, err := one[domain.Story](q.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", segment.StoryID))
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if story.Origin == domain.OriginAgentSession && !domain.ReportingUsableForChannel(story, channel) {
			return ErrAgentPrivate
		}
		if story.Origin == domain.OriginAgentSession && item.StoryID != "" && item.StoryID != segment.StoryID {
			return ErrAgentPrivate
		}
		if story.Origin == domain.OriginAgentSession {
			association, associationErr := stationCoverage(ctx, q, channel.ID, item.SegmentID)
			if associationErr != nil && !errors.Is(associationErr, ErrNotFound) {
				return associationErr
			}
			if errors.Is(associationErr, ErrNotFound) {
				needsProduction = true
			} else if item.Coverage != nil && (association.Coverage != item.Coverage.Coverage || association.PublicationID != item.Coverage.PublicationID) {
				return ErrCompletionInvalid
			}
		}
	}
	if channel.AgentSessionStation() && needsProduction {
		return agentProductionCheck(ctx, q, channel, now)
	}
	return nil
}

func guardAgentChannelSave(ctx context.Context, q querier, value domain.Channel) error {
	integration, err := agentSource(ctx, q, value.ID)
	if errors.Is(err, ErrNotFound) {
		if value.AgentSessionStation() {
			return ErrAgentPrivate
		}
		return nil
	}
	if err != nil {
		return err
	}
	if value.OwnerID != integration.OwnerID || value.Visibility != "private" || !value.AgentSessionStation() || value.ManualPublication() || len(value.SourceIDs) != 0 || len(value.TopicIDs) != 0 {
		return ErrAgentPrivate
	}
	return nil
}
