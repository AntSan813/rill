package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type soloCutWriter struct{ schema json.RawMessage }

func (w *soloCutWriter) Info() providers.Info {
	return providers.Info{Name: "solo-cut-fixture", Mode: "generated"}
}

func (w *soloCutWriter) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.schema = request.Schema
	draft := request.Input.(dialogueRevision).Draft
	return json.Marshal(providers.Dialogue{Format: domain.FormatSolo, Turns: []domain.Turn{draft.Turns[0], {HostID: draft.Turns[0].HostID, Kind: "commentary", Text: "That is the short version."}}})
}

func TestCutKeepsTheDraftFormat(t *testing.T) {
	channel := domain.DefaultChannel()
	policy := channel.CurationSettings()
	policy.AllowedFormats = []string{domain.FormatDiscussion, domain.FormatSolo}
	channel.Curation = &policy
	draft := providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{
		{HostID: channel.Hosts[0].ID, Kind: "fact", Text: strings.Repeat("detail ", 100), SourceIDs: []string{"report-1"}},
		{HostID: channel.Hosts[1].ID, Kind: "commentary", Text: strings.Repeat("detail ", 100)},
	}}
	writer := &soloCutWriter{}
	spec := DialogueSpec{Channel: channel, CitationIDs: []string{"report-1"}, MaxWords: 150, WritingEvidenceVersion: WritingPolicyVersion}
	_, err := spec.CutRevision(context.Background(), writer, dialogueJSON(t, draft))
	var rejection providers.Rejection
	if !errors.As(err, &rejection) || rejection != "dialogue selected a format the station does not allow" {
		t.Fatal("a cut switched a two-host draft to solo", err)
	}
	var schema struct {
		Properties struct {
			Format struct {
				Enum []string `json:"enum"`
			} `json:"format"`
		} `json:"properties"`
	}
	if json.Unmarshal(writer.schema, &schema) != nil || !reflect.DeepEqual(schema.Properties.Format.Enum, []string{domain.FormatDiscussion}) {
		t.Fatal("the cut's schema offered other formats", schema.Properties.Format.Enum)
	}
	if !reflect.DeepEqual(channel.CurationSettings().AllowedFormats, []string{domain.FormatDiscussion, domain.FormatSolo}) {
		t.Fatal("pinning the cut's format changed the caller's station")
	}
}
