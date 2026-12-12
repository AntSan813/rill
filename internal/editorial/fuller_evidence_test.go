package editorial_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type fullerBriefProbe struct {
	generated
	briefs []providers.Brief
}

func (probe *fullerBriefProbe) GenerateJSON(ctx context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	if brief, ok := r.Input.(providers.Brief); ok {
		probe.briefs = append(probe.briefs, brief)
	}
	return probe.generated.GenerateJSON(ctx, r)
}

func editorialArticleCapture(connector domain.Source, report domain.Article, text string) *domain.FullerEvidence {
	return &domain.FullerEvidence{Status: "acquired", SourceID: connector.ID, SourceVersion: connector.Version, PolicySHA256: connector.FullerEvidencePolicyHash(), URL: report.URL, CheckedAt: now, AcquiredAt: now, Extractor: "html-main-v1", Text: text, ContentSHA256: domain.SHA256Bytes([]byte("<article>" + text + "</article>")), TextSHA256: domain.SHA256Bytes([]byte(text))}
}

func TestInFeedFullArticleReachesWriterWithoutFetchPermission(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source("full-feed-writer", "Atlas releases an open language model for developers")
	connector := acquireScopedReport(t, db, "", "full-feed-writer", topic, report)
	text := strings.Repeat("Fictional source explains measured limits and research methods. ", 100) + "The captured detail appears past the original excerpt."
	capture := editorialArticleCapture(connector, report, text)
	capture.Status, capture.Extractor, capture.PolicySHA256 = "in_feed", "feed-text-v1", connector.InFeedEvidenceHash()
	report.FullerEvidence = capture
	connections, _ := db.Connections(ctx)
	if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	probe := &fullerBriefProbe{}
	p.Text = probe
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil || len(probe.briefs) == 0 {
		t.Fatal("could not prepare in-feed evidence", show, err)
	}
	for _, brief := range probe.briefs {
		seen := brief.Story.Sources[0]
		if seen.Excerpt != report.Excerpt || seen.FullerEvidence == nil || seen.FullerEvidence.Status != "in_feed" || seen.FullerEvidence.Text != text {
			t.Fatal("writer lost full text or replaced listener excerpt", brief)
		}
	}
	published, err := db.Segment(ctx, show.Items[0].SegmentID)
	if err != nil || published.Sources[0].Excerpt != report.Excerpt || published.Sources[0].FullerEvidence == nil || published.Sources[0].FullerEvidence.Text != text {
		t.Fatal("published evidence did not pin original feed/full text pair", published, err)
	}
}

func TestFullerEvidenceEnrichmentPreservesDialogueAndUpdatesUseCapture(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source("fuller-main", "Atlas releases an open language model for developers")
	connector := acquireScopedReport(t, db, "", "fuller", topic, report)
	channel, err := db.EnsureChannel(ctx, p.SnapshotChannel())
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	probe := &fullerBriefProbe{}
	p.Text = probe
	first, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := db.Segment(ctx, first.Items[0].SegmentID)
	oldCoverage, _ := db.StationCoverage(ctx, channel.ID, old.ID)
	baselineCalls := probe.calls
	connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted article"}
	connector, err = db.SaveSource(ctx, connector, connector.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	report.FullerEvidence = editorialArticleCapture(connector, report, "Synthetic richer details describing the fictional model's evaluation method.")
	if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	p.Now = func() time.Time { return now.Add(time.Minute) }
	pool, err := p.ListeningPool(ctx, "", false, now.Add(time.Minute))
	if err != nil || len(pool) != 1 || !pool[0].ScriptReady || pool[0].SegmentID != old.ID || pool[0].CoverageID != oldCoverage.CoverageID {
		t.Fatal("enrichment reopened/replaced immutable published coverage", pool, err)
	}
	again, err := prepareTestShow(p, ctx, 1)
	if err != nil || again.Items[0].SegmentID != old.ID || probe.calls != baselineCalls {
		t.Fatal("enrichment regenerated dialogue", again, probe.calls, err)
	}
	report.Excerpt = "A corrected fictional report describes different evaluation limits and an updated model license."
	report.FullerEvidence = editorialArticleCapture(connector, report, "Synthetic corrected article gives the updated license and evaluation limits.")
	if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	p.Now = func() time.Time { return now.Add(2 * time.Minute) }
	update, err := prepareTestShow(p, ctx, 1)
	if err != nil || update.Items[0].Mode != "update" || update.Items[0].SegmentID == old.ID {
		t.Fatal("changed RSS report did not produce its existing update", update, err)
	}
	seen := probe.briefs[len(probe.briefs)-1].Story.Sources[0].FullerEvidence
	current, _ := db.Segment(ctx, update.Items[0].SegmentID)
	if seen == nil || seen.Text != report.FullerEvidence.Text || current.Sources[0].FullerEvidence == nil || current.Sources[0].FullerEvidence.Text != seen.Text {
		t.Fatal("actual producer brief/publication lost captured article evidence", probe.briefs, current)
	}
	stillOld, _ := db.Segment(ctx, old.ID)
	if domain.JSONHash(stillOld) != domain.JSONHash(old) {
		t.Fatal("new richer update mutated old transcript")
	}
}

func TestFullerEvidenceOriginDeselectionCannotReuseScriptViaSharedURL(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source("shared-fuller", "Atlas releases an open language model for developers")
	first := acquireScopedReport(t, db, "", "first", topic, report)
	second := acquireScopedReport(t, db, "", "second", topic, report)
	second.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted article"}
	second, err = db.SaveSource(ctx, second, second.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	var secondConnections []domain.Connection
	for _, conn := range connections {
		if conn.SourceID == second.ID {
			secondConnections = append(secondConnections, conn)
		}
	}
	report.FullerEvidence = editorialArticleCapture(second, report, "Synthetic additional article evidence from the second selected connector.")
	if _, err = db.ImportSource(ctx, second, secondConnections, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	channel := p.SnapshotChannel()
	channel.SourceIDs = []string{first.ID, second.ID}
	channel, err = db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := db.Segment(ctx, show.Items[0].SegmentID)
	coverage, _ := db.StationCoverage(ctx, channel.ID, old.ID)
	if old.Sources[0].FullerEvidence == nil {
		t.Fatal("fixture did not publish permitted richer evidence")
	}
	channel.SourceIDs = []string{first.ID}
	p.SetChannel(channel)
	pool, err := p.ListeningPool(ctx, "", false, now)
	if err != nil || len(pool) != 1 || pool[0].ScriptReady || pool[0].CoverageID != coverage.CoverageID {
		t.Fatal("deselected fuller origin remained script-ready or reset heard identity", pool, err)
	}
	next, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := db.Segment(ctx, next.Items[0].SegmentID)
	if current.ID == old.ID || current.Sources[0].FullerEvidence != nil {
		t.Fatal("new scoped dialogue retained unselected article capture", current)
	}
	stillOld, _ := db.Segment(ctx, old.ID)
	if domain.JSONHash(old) != domain.JSONHash(stillOld) {
		t.Fatal("deselection altered published historical evidence")
	}
}

func TestFullerEvidenceUpdateDoesNotSendDeselectedCaptureInPrevious(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source("shared-update", "Atlas releases an open language model for developers")
	first := acquireScopedReport(t, db, "", "feed-context", topic, report)
	second := acquireScopedReport(t, db, "", "article-context", topic, report)
	second.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic permitted article"}
	second, err = db.SaveSource(ctx, second, second.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	for _, connection := range connections {
		if connection.SourceID == second.ID {
			report.FullerEvidence = editorialArticleCapture(second, report, "PRIOR ARTICLE ONLY FROM DESELECTED CONNECTOR")
			if _, err = db.ImportSource(ctx, second, []domain.Connection{connection}, []domain.Article{report}, 0, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	channel := p.SnapshotChannel()
	channel.SourceIDs = []string{first.ID, second.ID}
	channel, err = db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	probe := &fullerBriefProbe{}
	p.Text = probe
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := db.Segment(ctx, show.Items[0].SegmentID)
	channel.SourceIDs = []string{first.ID}
	p.SetChannel(channel)
	report.FullerEvidence = nil
	report.Excerpt = "A corrected fictional report changes the evaluation limits and licensing terms."
	for _, connection := range connections {
		if connection.SourceID == first.ID {
			if _, err = db.ImportSource(ctx, first, []domain.Connection{connection}, []domain.Article{report}, 0, now.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.Now = func() time.Time { return now.Add(time.Minute) }
	update, err := prepareTestShow(p, ctx, 1)
	if err != nil || update.Items[0].Mode != "update" {
		t.Fatal("fixture did not create material RSS update", update, err)
	}
	brief := probe.briefs[len(probe.briefs)-1]
	if brief.Previous != nil || brief.Story.Sources[0].FullerEvidence != nil {
		t.Fatal("update writer/review received prior unselected article text", brief)
	}
	stillOld, _ := db.Segment(ctx, old.ID)
	if old.Sources[0].FullerEvidence == nil || domain.JSONHash(stillOld) != domain.JSONHash(old) {
		t.Fatal("brief fencing mutated immutable prior evidence")
	}
}
