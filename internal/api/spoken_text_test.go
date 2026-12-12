package api_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type moneySpeech struct{ received chan []domain.Turn }

func (*moneySpeech) Info() providers.Info {
	return providers.Info{Name: "money-fixture", Model: "speech", Mode: "generated"}
}
func (*moneySpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	panic("expected whole dialogue")
}
func (p *moneySpeech) SynthesizeDialogue(_ context.Context, r providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.received <- r.Turns
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func TestSpokenNumbersLeaveStoredAndListenerTranscriptCaptionTextUnchanged(t *testing.T) {
	ctx := context.Background()
	speech := &moneySpeech{received: make(chan []domain.Turn, 1)}
	s, h := setup(t, speech)
	channel, err := s.Store.Channel(ctx, "ai-tech")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.Import(ctx, []domain.Article{{URL: "https://example.com/valuation", Publisher: "Fixture", Title: "A fictional valuation", Excerpt: "A fictional number fixture.", PublishedAt: now.Add(-time.Hour)}}, now); err != nil {
		t.Fatal(err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing fixture story", err)
	}
	story := stories[0]
	segment := domain.Segment{ID: "spoken-caption", CacheKey: "spoken-caption", ChannelID: channel.ID, StoryID: story.ID, StoryVersion: story.Version, Title: story.Title, Hosts: channel.Hosts, Sources: story.Sources, CreatedAt: now, Turns: []domain.Turn{
		{HostID: channel.Hosts[0].ID, Kind: "fact", Text: "It is valued at $15 billion, up 3.7% in 2026.", SourceIDs: []string{story.Sources[0].ID}},
		{HostID: channel.Hosts[1].ID, Kind: "question", Text: "Was the round $250 million?"},
	}}
	show := domain.Show{ID: "spoken-caption-show", ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: story.ID, Title: story.Title}}}
	if err := s.Store.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/segments/" + segment.ID
	read := func() domain.Segment {
		t.Helper()
		var value domain.Segment
		if err := json.Unmarshal(request(t, h, "GET", path, nil, 200).Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := read()
	request(t, h, "POST", path+"/audio", map[string]any{}, 200)
	var heard []domain.Turn
	select {
	case heard = <-speech.received:
	default:
		t.Fatal("missing speech request")
	}
	if heard[0].Text != "It is valued at fifteen billion dollars, up three point seven percent in 2026." || heard[1].Text != "Was the round two hundred fifty million dollars?" {
		t.Fatal("speech did not receive normalized words", heard)
	}
	after := read()
	stored, err := s.Store.Segment(ctx, segment.ID)
	if err != nil || !reflect.DeepEqual(segment.Turns, stored.Turns) || !reflect.DeepEqual(before.Turns, after.Turns) || !reflect.DeepEqual(after.Turns, segment.Turns) {
		t.Fatal("recording changed persisted or listener transcript/caption data", err)
	}
	// The public transcript is a separate projection of the same frozen script.
	var public struct {
		Segments []publicSegmentView `json:"segments"`
	}
	if err := json.Unmarshal(request(t, h, "GET", "/v1/public/stations/ai-tech", nil, 200).Body.Bytes(), &public); err != nil {
		t.Fatal(err)
	}
	if len(public.Segments) != 1 || len(public.Segments[0].Transcript) != 2 || public.Segments[0].Transcript[0].Text != segment.Turns[0].Text || public.Segments[0].Transcript[1].Text != segment.Turns[1].Text {
		t.Fatal("public transcript changed", public)
	}
}
