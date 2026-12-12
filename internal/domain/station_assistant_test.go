package domain

import (
	"encoding/json"
	"testing"
)

func TestStationSetupProposalAcceptsQuickTakeWrites(t *testing.T) {
	channel := DefaultChannel()
	channel.SourceMode = SourcesOriginalOnly
	proposal := StationSetupProposal{Name: "Research", AllowedFormats: []string{FormatDiscussion}, PreferredDepth: "auto"}
	if err := ValidateStationSetupProposal(proposal, channel, nil, nil); err != nil {
		t.Fatal("supported setup rejected", err)
	}
	for _, formats := range [][]string{{FormatQuickTake}, {FormatQuickTake, FormatDiscussion}} {
		proposal.AllowedFormats = formats
		if err := ValidateStationSetupProposal(proposal, channel, nil, nil); err != nil {
			t.Fatal("setup rejected a read-compatible presentation", formats, err)
		}
	}
}

func TestStationSetupProposalRetainsLegacyDuration(t *testing.T) {
	for _, legacy := range []string{"", `,"max_segment_seconds":120`} {
		var proposal StationSetupProposal
		if err := json.Unmarshal([]byte(`{"name":"Research","description":"Careful reporting","source_ids":[],"topic_ids":[],"allowed_formats":["two_host"],"preferred_depth":"auto","explanation":"Follow the reporting"`+legacy+`}`), &proposal); err != nil {
			t.Fatal(err)
		}
		channel := DefaultChannel()
		channel.SourceMode = SourcesOriginalOnly
		if err := ValidateStationSetupProposal(proposal, channel, nil, nil); err != nil {
			t.Fatalf("duration-free or legacy proposal rejected: %v", err)
		}
		raw, err := json.Marshal(proposal)
		if err != nil {
			t.Fatal(err)
		}
		var wire map[string]json.RawMessage
		if err = json.Unmarshal(raw, &wire); err != nil {
			t.Fatal(err)
		}
		if legacy != "" && string(wire["max_segment_seconds"]) != "120" {
			t.Fatalf("legacy duration was lost in proposal round trip: %s", raw)
		}
		if legacy == "" && wire["max_segment_seconds"] != nil {
			t.Fatalf("duration-free model proposal gained an unpinned default: %s", raw)
		}
	}
}
