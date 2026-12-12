package domain_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
)

func TestQuickTakePolicyRemainsReadableAndWritable(t *testing.T) {
	for _, formats := range [][]string{{domain.FormatQuickTake}, {domain.FormatQuickTake, domain.FormatDiscussion}} {
		var channel domain.Channel
		raw, err := json.Marshal(domain.Channel{Curation: &domain.CurationSettings{AllowedFormats: formats, NarratorHostID: "jules"}})
		if err != nil || json.Unmarshal(raw, &channel) != nil {
			t.Fatal("stored policy could not be read", err)
		}
		policy := channel.CurationSettings()
		if !reflect.DeepEqual(policy.AllowedFormats, formats) || policy.NarratorHostID != "jules" {
			t.Fatal("stored policy was discarded", policy)
		}
		if !policy.ValidPresentation() {
			t.Fatal("stored policy no longer passes reader validation", policy)
		}
		if !policy.ValidPresentationForWrite() {
			t.Fatal("new presentation write rejected read-compatible quick_take", policy)
		}
	}
}

func TestChannelNarratorUsesConfiguredHostAndFallsBackForStaleSettings(t *testing.T) {
	channel := domain.DefaultChannel()
	for _, test := range []struct{ id, want string }{
		{"", channel.Hosts[0].ID},
		{channel.Hosts[1].ID, channel.Hosts[1].ID},
		{"removed-host", channel.Hosts[0].ID},
	} {
		channel.Curation = &domain.CurationSettings{NarratorHostID: test.id}
		if got := channel.Narrator(); got.ID != test.want {
			t.Fatalf("narrator %q = %+v, want %q", test.id, got, test.want)
		}
	}
	channel.Hosts = nil
	if got := channel.Narrator(); got != (domain.Host{}) {
		t.Fatalf("empty cast narrator = %+v", got)
	}
}
