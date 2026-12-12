package editorial_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type selectedFormatProbe struct {
	format   string
	requests []providers.JSONRequest
}

func (*selectedFormatProbe) Info() providers.Info {
	return providers.Info{Name: "fixture", Mode: "generated"}
}
func (probe *selectedFormatProbe) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	probe.requests = append(probe.requests, request)
	if request.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	brief := request.Input.(providers.Brief)
	// The preview fixture honors the first allowed format; pin the selected
	// fixture output separately to exercise generation's multiple-choice path.
	policy := brief.Channel.CurationSettings()
	policy.AllowedFormats = []string{probe.format}
	brief.Channel.Curation = &policy
	request.Input = brief
	return (providers.Preview{}).GenerateJSON(ctx, request)
}

func TestAutomaticPreparationStoresSelectedFormatAndPreservesPriorPublication(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	channel := p.SnapshotChannel()
	policy := channel.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatDiscussion, domain.FormatSolo, domain.FormatCritique}
	policy.PreferredDepth = "auto"
	channel.Curation = &policy
	var err error
	channel, err = db.SaveChannel(ctx, channel, channel.SettingsVersion)
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	probe := &selectedFormatProbe{format: domain.FormatSolo}
	p.Text = probe
	report := source("format-report", "A fictional limited model experiment")
	report.Excerpt += strings.Repeat(" supported fictional reporting detail", 80)
	importAll(t, db, report)
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	solo, err := db.Segment(ctx, show.Items[0].SegmentID)
	if err != nil || solo.Format != domain.FormatSolo || len(solo.Hosts) != 2 {
		t.Fatal("selected solo format or frozen cast lost", solo, err)
	}
	for _, turn := range solo.Turns {
		if turn.HostID != channel.Hosts[0].ID {
			t.Fatal("solo publication speaks with another host")
		}
	}
	// New evidence creates the next publication; selecting critique cannot
	// replace the original transcript or cast.
	probe.format = domain.FormatCritique
	report.Excerpt = "A corrected fictional report adds a supported limit to the experiment." + strings.Repeat(" supported fictional reporting detail", 80)
	importAll(t, db, report)
	next, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	critique, err := db.Segment(ctx, next.Items[0].SegmentID)
	if err != nil || critique.Format != domain.FormatCritique || critique.ID == solo.ID {
		t.Fatal("new selected format not published", critique, err)
	}
	prior, err := db.Segment(ctx, solo.ID)
	if err != nil || domain.JSONHash(prior) != domain.JSONHash(solo) {
		t.Fatal("new format rewrote prior publication", err)
	}
	if len(probe.requests) != 4 {
		t.Fatal("generation did not use one writer/review pair per publication")
	}
}
