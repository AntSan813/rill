package editorial

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type stationSetupPromptWriter struct{ request providers.JSONRequest }

func (*stationSetupPromptWriter) Info() providers.Info {
	return providers.Info{Name: "assistant-prompt-fixture", Mode: "generated"}
}

func (writer *stationSetupPromptWriter) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	writer.request = request
	return json.RawMessage(`{"name":"Research","description":"Careful explanations","brief":"Cover research carefully.","source_ids":[],"topic_ids":[],"allowed_formats":["two_host"],"preferred_depth":"auto","explanation":"Follow the reporting."}`), nil
}

func TestStationSetupSchemaHasNoDurationField(t *testing.T) {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(stationSetupSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if _, exists := schema.Properties["max_segment_seconds"]; exists {
		t.Fatal("station setup still asks the writer for a duration ceiling")
	}
	for _, name := range schema.Required {
		if name == "max_segment_seconds" {
			t.Fatal("station setup still requires a duration ceiling")
		}
	}
}

func TestStationSetupPromptExcludesDeprecatedTiming(t *testing.T) {
	channel := domain.DefaultChannel()
	channel.SourceMode = domain.SourcesOriginalOnly
	policy := channel.CurationSettings()
	policy.MaxSegmentSeconds, policy.LongFormSeconds = 360, 540
	channel.Curation = &policy
	writer := &stationSetupPromptWriter{}
	if _, err := (&Producer{}).SuggestStationSetup(context.Background(), writer, channel, "Help explain research.", nil, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(writer.request)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"max_segment_seconds", "long_form_seconds"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("deprecated timing remains in assistant prompt: %s", raw)
		}
	}
	for _, field := range []string{"allowed_formats", "preferred_depth"} {
		if !strings.Contains(string(raw), field) {
			t.Fatalf("assistant prompt lost presentation %s: %s", field, raw)
		}
	}
}
