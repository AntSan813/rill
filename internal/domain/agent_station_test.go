package domain_test

import (
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

var agentFixtureTime = time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

func agentReportFixture(at time.Time) domain.AgentReport {
	return domain.AgentReport{EventID: "event-1", SourceEventID: "parent-1", SessionID: "session-1", WorkItemID: "invitation", WorkItemTitle: "Invitation accounts", DevelopmentID: "decision-1", Material: true, EventTime: at, Actor: "producer", Kind: "implementation_claim", Status: "agent_reported_complete", Summary: "The agent reports the invitation flow implemented.", Excerpt: "The owner can invite an account; deployment remains untested.", Evidence: []domain.AgentEvidence{{Kind: "agent_claim", Locator: "session:session-1/event:parent-1/record:42"}}}
}

func TestAgentReportSeparatesImmutableEventsFromMaterialEquality(t *testing.T) {
	at := agentFixtureTime
	a := agentReportFixture(at)
	if err := a.Validate(at, at); err != nil {
		t.Fatal(err)
	}
	b := a
	b.EventID, b.DevelopmentID, b.Actor = "event-2", "decision-2", "different actor"
	b.EventTime = at.Add(-time.Minute)
	b.Excerpt = "A differently selected permitted excerpt."
	b.Summary = " THE agent reports  the invitation flow implemented. "
	b.Evidence = []domain.AgentEvidence{{Kind: "agent_claim", Locator: "session:other/event:other/record:5"}}
	if domain.AgentReportHash(a) == domain.AgentReportHash(b) {
		t.Fatal("event immutability omitted provenance")
	}
	if domain.AgentMaterialHash(a) != domain.AgentMaterialHash(b) {
		t.Fatal("metadata or formatting renewed material content")
	}
	b.Status = "blocked"
	if domain.AgentMaterialHash(a) == domain.AgentMaterialHash(b) {
		t.Fatal("changed current status was lost")
	}
	exit := 0
	a.Kind, a.Status = "verification", "observed_check"
	a.Evidence = []domain.AgentEvidence{{Kind: "observed_check", Locator: "session:one/event:check/record:1", Check: "scripts/go.sh test ./internal/auth", ExitCode: &exit, Scope: "Local account tests"}}
	b = a
	b.Evidence = append(append([]domain.AgentEvidence{}, a.Evidence...), a.Evidence[0])
	b.Evidence[1].Locator = "session:one/event:check/record:2"
	if domain.AgentMaterialHash(a) != domain.AgentMaterialHash(b) {
		t.Fatal("duplicate check references manufactured development")
	}
}

func TestAgentMaterialEqualityRetainsCheckOutcomeAndScope(t *testing.T) {
	at := agentFixtureTime
	exit := 0
	a := agentReportFixture(at)
	a.Kind, a.Status = "verification", "observed_check"
	a.Evidence = []domain.AgentEvidence{{Kind: "observed_check", Locator: "session:one/event:check/record:1", Check: "Fixture account check", ExitCode: &exit, Scope: "Invitation flow"}}
	for name, mutate := range map[string]func(*domain.AgentEvidence){
		"failed-check":    func(e *domain.AgentEvidence) { failed := 1; e.ExitCode = &failed },
		"different-check": func(e *domain.AgentEvidence) { e.Check = "Fixture ownership check" },
		"different-scope": func(e *domain.AgentEvidence) { e.Scope = "Password recovery" },
	} {
		t.Run(name, func(t *testing.T) {
			b := a
			b.Evidence = append([]domain.AgentEvidence{}, a.Evidence...)
			mutate(&b.Evidence[0])
			if domain.AgentMaterialHash(a) == domain.AgentMaterialHash(b) {
				t.Fatal("a changed observed check was treated as the current material state")
			}
			// Returning to the prior state differs from the intervening state.
			c := agentReportFixture(at.Add(time.Minute))
			c.Kind, c.Status, c.Evidence = a.Kind, a.Status, a.Evidence
			if domain.AgentMaterialHash(c) != domain.AgentMaterialHash(a) || domain.AgentMaterialHash(c) == domain.AgentMaterialHash(b) {
				t.Fatal("a later reversal lost its material identity")
			}
		})
	}
}

func TestAgentReportHashPinsEachProvenanceField(t *testing.T) {
	a := agentReportFixture(agentFixtureTime)
	zoned := a
	zoned.EventTime = a.EventTime.In(time.FixedZone("fixture", 2*60*60))
	if domain.AgentReportHash(a) != domain.AgentReportHash(zoned) {
		t.Fatal("the same event instant acquired a different hash in another timezone")
	}
	for name, mutate := range map[string]func(*domain.AgentReport){
		"source-event": func(r *domain.AgentReport) { r.SourceEventID = "parent-2" },
		"session":      func(r *domain.AgentReport) { r.SessionID = "session-2" },
		"event-time":   func(r *domain.AgentReport) { r.EventTime = r.EventTime.Add(time.Second) },
		"actor":        func(r *domain.AgentReport) { r.Actor = "another producer" },
		"excerpt":      func(r *domain.AgentReport) { r.Excerpt = "A different selected excerpt." },
		"locator":      func(r *domain.AgentReport) { r.Evidence[0].Locator = "session:session-1/event:parent-1/record:43" },
	} {
		t.Run(name, func(t *testing.T) {
			b := a
			b.Evidence = append([]domain.AgentEvidence{}, a.Evidence...)
			mutate(&b)
			if domain.AgentReportHash(a) == domain.AgentReportHash(b) {
				t.Fatal("immutable event hash omitted changed provenance")
			}
			if domain.AgentMaterialHash(a) != domain.AgentMaterialHash(b) {
				t.Fatal("provenance alone changed the material state")
			}
		})
	}
}

func TestAgentReportRejectsUnattributedChecksPathsAndFutureDates(t *testing.T) {
	at := agentFixtureTime
	for name, mutate := range map[string]func(*domain.AgentReport){
		"claim-upgraded-to-check":     func(r *domain.AgentReport) { r.Status = "observed_check" },
		"claim-reclassified-as-check": func(r *domain.AgentReport) { r.Kind, r.Status = "verification", "observed_check" },
		"check-fields-on-claim": func(r *domain.AgentReport) {
			exit := 0
			r.Evidence[0].Check, r.Evidence[0].ExitCode = "Fixture check", &exit
		},
		"missing-reviewed-development": func(r *domain.AgentReport) { r.DevelopmentID = "" },
		"absolute-path":                func(r *domain.AgentReport) { r.Excerpt = "Read /home/example/private/session.jsonl" },
		"future-event":                 func(r *domain.AgentReport) { r.EventTime = at.Add(6 * time.Minute) },
		"raw-locator":                  func(r *domain.AgentReport) { r.Evidence[0].Locator = "/tmp/session.jsonl" },
	} {
		t.Run(name, func(t *testing.T) {
			r := agentReportFixture(at)
			mutate(&r)
			if err := r.Validate(at, at); err == nil {
				t.Fatal("invalid report accepted")
			}
		})
	}
}

func TestAgentCollectionGapUsesBothReceiptAndScanDates(t *testing.T) {
	at := agentFixtureTime
	s := domain.AgentSource{Enabled: true, CredentialConfigured: true, LastReceivedAt: at, LastCollectedAt: at.Add(-3 * time.Hour)}
	if s.Health(at) != "collection_gap" {
		t.Fatal("new receipt hid an old scan gap")
	}
	s.LastCollectedAt = at
	if s.Health(at) != "healthy" || s.Health(at.Add(3*time.Hour)) != "collection_gap" {
		t.Fatal("collection health did not age")
	}
	if s.Health(at.Add(domain.AgentCollectionGap)) != "healthy" || s.Health(at.Add(domain.AgentCollectionGap+time.Nanosecond)) != "collection_gap" {
		t.Fatal("the two-hour collection gap boundary changed")
	}
	s.LastReceivedAt = at.Add(-3 * time.Hour)
	if s.Health(at) != "collection_gap" {
		t.Fatal("a current scan hid an old receipt gap")
	}
	s.LastReceivedAt = time.Time{}
	if s.Health(at) != "unknown" {
		t.Fatal("an absent receipt was treated as a successful collection")
	}
	s.LastReceivedAt, s.LastCollectedAt = at, time.Time{}
	if s.Health(at) != "unknown" {
		t.Fatal("an absent scan was treated as a successful collection")
	}
	s.LastCollectedAt, s.CredentialConfigured = at, false
	if s.Health(at) != "disabled" {
		t.Fatal("a source without an active credential appears healthy")
	}
	s.CredentialConfigured = true
	s.Enabled = false
	if s.Health(at) != "disabled" {
		t.Fatal("disabled source appears healthy")
	}
}

func TestAgentBatchCollectionClockBounds(t *testing.T) {
	at := agentFixtureTime
	for _, test := range []struct {
		name      string
		collected time.Time
		valid     bool
	}{
		{"current", at, true},
		{"permitted-clock-skew", at.Add(5 * time.Minute), true},
		{"excess-clock-skew", at.Add(5*time.Minute + time.Nanosecond), false},
		{"oldest-supported", at.Add(-90 * 24 * time.Hour), true},
		{"older-than-supported", at.Add(-90*24*time.Hour - time.Nanosecond), false},
		{"missing-clock", time.Time{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			batch := domain.AgentBatch{RequestID: "heartbeat", ProjectID: "finalfm", Harness: "codex", CollectedAt: test.collected, Reports: []domain.AgentReport{}}
			if valid := batch.Validate(at) == nil; valid != test.valid {
				t.Fatalf("collection clock accepted=%v; want %v", valid, test.valid)
			}
		})
	}
}
