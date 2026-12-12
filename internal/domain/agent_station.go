package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	OriginAgentSession      = "agent_session"
	SourcesAgentSession     = "agent_session"
	AgentBatchLimit         = 32
	AgentBodyLimit          = 256 * 1024
	AgentStoryEvidenceLimit = 12
	AgentCollectionGap      = 2 * time.Hour
)

var agentIdentity = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,159}$`)
var agentLocator = regexp.MustCompile(`^session:[A-Za-z0-9._:-]+/event:[A-Za-z0-9._:-]+/record:[0-9]+$`)
var localAbsolutePath = regexp.MustCompile(`(?i)(/(home|users|tmp|var|root|private|mnt|media)/|[A-Z]:[\\/]|~/)`)

// AgentSource is a private push connector, separate from reusable RSS sources.
// The one active credential hash belongs to its storage row, never this value.
type AgentSource struct {
	StationID            string    `json:"station_id"`
	ProjectID            string    `json:"project_id"`
	Harness              string    `json:"harness"`
	Revision             int       `json:"revision"`
	Enabled              bool      `json:"enabled"`
	CredentialConfigured bool      `json:"credential_configured"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
	LastReceivedAt       time.Time `json:"last_received_at,omitzero"`
	LastCollectedAt      time.Time `json:"last_collected_at,omitzero"`
}

type AgentSourceRequest struct {
	Revision        int    `json:"revision"`
	SettingsVersion int    `json:"settings_version"`
	ProjectID       string `json:"project_id"`
	Harness         string `json:"harness"`
	Enabled         bool   `json:"enabled"`
}

// Observed checks are collector-supplied receipts. The service never executes
// the command, reads a local locator, or verifies the collector's assertion.
type AgentEvidence struct {
	Kind     string `json:"kind"`
	Locator  string `json:"locator"`
	Check    string `json:"check,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Scope    string `json:"scope,omitempty"`
}

type AgentReport struct {
	EventID       string          `json:"event_id"`
	SourceEventID string          `json:"source_event_id"`
	SessionID     string          `json:"session_id"`
	WorkItemID    string          `json:"work_item_id"`
	WorkItemTitle string          `json:"work_item_title"`
	DevelopmentID string          `json:"development_id"`
	Material      bool            `json:"material"`
	EventTime     time.Time       `json:"event_time"`
	Actor         string          `json:"actor"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	Summary       string          `json:"summary"`
	Excerpt       string          `json:"excerpt"`
	Evidence      []AgentEvidence `json:"evidence"`
}

type AgentBatch struct {
	RequestID   string        `json:"request_id"`
	ProjectID   string        `json:"project_id"`
	Harness     string        `json:"harness"`
	CollectedAt time.Time     `json:"collected_at"`
	Reports     []AgentReport `json:"reports"`
}

type AgentEventReceipt struct {
	EventID     string `json:"event_id"`
	PayloadHash string `json:"payload_hash"`
	ReportID    string `json:"report_id"`
	StoryID     string `json:"story_id"`
	Development int    `json:"development"`
	Status      string `json:"status"`
}

type AgentBatchReceipt struct {
	StationID          string              `json:"station_id"`
	ProjectID          string              `json:"project_id"`
	Harness            string              `json:"harness"`
	RequestID          string              `json:"request_id"`
	RequestPayloadHash string              `json:"request_payload_hash"`
	ReceivedAt         time.Time           `json:"received_at"`
	Events             []AgentEventReceipt `json:"events"`
}

type AgentReportRecord struct {
	AgentEventReceipt
	Report     AgentReport `json:"report"`
	ReceivedAt time.Time   `json:"received_at"`
}

func SHA256(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

// The full event fingerprint pins every normalized field. It is distinct from
// the current material fingerprint and from the exact HTTP-body receipt hash.
func AgentReportHash(report AgentReport) string {
	report.EventTime = report.EventTime.UTC()
	raw, _ := json.Marshal(report)
	return SHA256(raw)
}

// AgentMaterialHash is an explicit equality baseline, not semantic novelty.
// Receipt locations, timestamps, actor labels and raw output formatting cannot
// renew airtime. A later reversal may recur after the current state changes.
func AgentMaterialHash(report AgentReport) string {
	normalize := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), " ")) }
	checks := []string{}
	seenChecks := map[string]bool{}
	for _, evidence := range report.Evidence {
		if evidence.Kind == "observed_check" && evidence.ExitCode != nil {
			check := normalize(evidence.Check) + "\x00" + fmt.Sprint(*evidence.ExitCode) + "\x00" + normalize(evidence.Scope)
			if !seenChecks[check] {
				checks = append(checks, check)
				seenChecks[check] = true
			}
		}
	}
	sort.Strings(checks)
	raw, _ := json.Marshal([]any{report.Kind, report.Status, normalize(report.Summary), checks})
	return SHA256(raw)
}

func agentText(value string, maximum int) bool {
	return strings.TrimSpace(value) != "" && len([]rune(value)) <= maximum && !strings.ContainsRune(value, '\x00') && !localAbsolutePath.MatchString(value)
}

func (batch AgentBatch) Validate(now time.Time) error {
	if !agentIdentity.MatchString(batch.RequestID) || !agentIdentity.MatchString(batch.ProjectID) || batch.Harness != "codex" || len(batch.Reports) > AgentBatchLimit || batch.Reports == nil {
		return fmt.Errorf("provide request/project IDs, the codex harness, and an explicit array of at most 32 reports")
	}
	if batch.CollectedAt.IsZero() || batch.CollectedAt.After(now.Add(5*time.Minute)) || batch.CollectedAt.Before(now.Add(-90*24*time.Hour)) {
		return fmt.Errorf("collected_at must be within the last 90 days and at most five minutes in the future")
	}
	seen := map[string]bool{}
	for _, report := range batch.Reports {
		if err := report.Validate(batch.CollectedAt, now); err != nil {
			return err
		}
		if seen[report.EventID] {
			return fmt.Errorf("include each event_id once per batch")
		}
		seen[report.EventID] = true
	}
	return nil
}

func (report AgentReport) Validate(collectedAt, now time.Time) error {
	for _, id := range []string{report.EventID, report.SourceEventID, report.SessionID, report.WorkItemID} {
		if !agentIdentity.MatchString(id) {
			return fmt.Errorf("use event/session/work-item IDs of 1–160 letters, numbers, periods, underscores, colons or hyphens")
		}
	}
	if report.Material && !agentIdentity.MatchString(report.DevelopmentID) || !report.Material && report.DevelopmentID != "" && !agentIdentity.MatchString(report.DevelopmentID) {
		return fmt.Errorf("a material report requires a reviewed development_id")
	}
	if report.EventTime.IsZero() || report.EventTime.After(now.Add(5*time.Minute)) || report.EventTime.After(collectedAt.Add(5*time.Minute)) || report.EventTime.Before(now.Add(-90*24*time.Hour)) {
		return fmt.Errorf("event_time must be within 90 days and cannot be more than five minutes ahead of collection or receipt")
	}
	if !agentText(report.WorkItemTitle, 200) || !agentText(report.Actor, 120) || !agentText(report.Summary, 1500) || !agentText(report.Excerpt, 4000) || len(report.Evidence) < 1 || len(report.Evidence) > 8 {
		return fmt.Errorf("provide a title (200), actor (120), summary (1500), excerpt (4000), and 1–8 redacted evidence references without local absolute paths")
	}
	switch report.Kind {
	case "decision", "implementation_claim", "verification", "blocker", "correction":
	default:
		return fmt.Errorf("choose decision, implementation_claim, verification, blocker or correction")
	}
	switch report.Status {
	case "proposed", "in_progress", "agent_reported_complete", "observed_check", "blocked":
	default:
		return fmt.Errorf("use an explicitly attributed report status")
	}
	claims, checks := 0, 0
	for _, evidence := range report.Evidence {
		if len(evidence.Locator) > 240 || !agentLocator.MatchString(evidence.Locator) {
			return fmt.Errorf("use an opaque session:<id>/event:<id>/record:<number> evidence locator")
		}
		switch evidence.Kind {
		case "agent_claim":
			claims++
			if evidence.Check != "" || evidence.ExitCode != nil || evidence.Scope != "" {
				return fmt.Errorf("agent claims cannot contain an observed-check receipt")
			}
		case "observed_check":
			checks++
			if !agentText(evidence.Check, 500) || evidence.ExitCode == nil || *evidence.ExitCode < -255 || *evidence.ExitCode > 255 || !agentText(evidence.Scope, 1000) {
				return fmt.Errorf("collector-observed checks require a command (500), integer exit_code (-255–255), and scope (1000)")
			}
		default:
			return fmt.Errorf("evidence must be an agent_claim or collector-observed_check")
		}
	}
	if report.Kind == "verification" && (report.Status != "observed_check" || checks == 0 || claims != 0) || report.Kind == "implementation_claim" && (claims == 0 || report.Status == "observed_check") || report.Status == "observed_check" && (checks == 0 || report.Kind != "verification" && report.Kind != "correction") || report.Status == "agent_reported_complete" && claims == 0 {
		return fmt.Errorf("keep agent completion claims separate from collector-observed checks; a check verifies only its stated scope")
	}
	return nil
}

func (source AgentSource) Health(now time.Time) string {
	if !source.Enabled || !source.CredentialConfigured {
		return "disabled"
	}
	if source.LastReceivedAt.IsZero() || source.LastCollectedAt.IsZero() {
		return "unknown"
	}
	if now.Sub(source.LastReceivedAt) > AgentCollectionGap || now.Sub(source.LastCollectedAt) > AgentCollectionGap {
		return "collection_gap"
	}
	return "healthy"
}

func (channel Channel) AgentSessionStation() bool { return channel.SourceMode == SourcesAgentSession }

// The same identity predicate precedes station production and context ranking.
// Push configuration state is rechecked by the store at the I/O boundary.
func ReportingUsableForChannel(story Story, channel Channel) bool {
	if channel.AgentSessionStation() {
		return channel.Visibility == "private" && !channel.ManualPublication() && story.Origin == OriginAgentSession && story.ChannelID == channel.ID && story.AcquisitionScope == channel.OwnerID && story.DevelopmentVersion > 0
	}
	return ReportingUsable(story, channel.OwnerID)
}
