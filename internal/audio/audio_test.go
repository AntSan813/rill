package audio_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/audio/audiotest"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type speech struct {
	calls   int
	failAt  int
	invalid bool
	voices  []string
}

func (s *speech) Info() providers.Info {
	return providers.Info{Name: "fixture", Model: "pcm", Mode: "generated"}
}
func (s *speech) Synthesize(ctx context.Context, r providers.SpeechRequest) (providers.Audio, error) {
	s.calls++
	s.voices = append(s.voices, r.Voice)
	if s.calls == s.failAt {
		return providers.Audio{}, errors.New("speech failed")
	}
	if s.invalid {
		return providers.Audio{PCM: []byte{1}, SampleRate: 24000, Channels: 1}, nil
	}
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

type reader struct{ segment domain.Segment }

func (r reader) Segment(context.Context, string) (domain.Segment, error) { return r.segment, nil }

func TestRecordingCachingCastAndStandaloneTransitions(t *testing.T) {
	ctx := context.Background()
	tts := &speech{}
	m := &audio.Manager{Dir: t.TempDir(), Speech: tts}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "segment", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "First turn"}, {HostID: hosts[1].ID, Text: "Second turn"}}}
	asset, err := m.RenderSegment(ctx, segment, hosts)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(asset.Path)
	if err != nil {
		t.Fatal(err)
	}
	suffix, contentType := audiotest.StoredFormat(audio.WriteOpusRecordings, 24000)
	if !audiotest.IsContainer(raw, suffix) || filepath.Ext(asset.Path) != suffix || asset.ContentType() != contentType {
		t.Fatal("recording format disagrees with the release writer policy")
	}
	if asset.DurationSeconds < 0.319 || asset.DurationSeconds > 0.321 || tts.voices[0] != "marin" || tts.voices[1] != "cedar" {
		t.Fatal("duration or host voices are wrong")
	}
	if again, err := m.RenderSegment(ctx, segment, hosts); err != nil || again.Key != asset.Key || tts.calls != 2 {
		t.Fatal("cached segment billed twice")
	}
	show := domain.Show{ID: "show", Items: []domain.ShowItem{{SegmentID: segment.ID, BridgeAfter: []domain.Turn{{HostID: hosts[0].ID, Text: "Next story"}}}, {SegmentID: segment.ID}}}
	showAsset, err := m.RenderShow(ctx, show, reader{segment}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if tts.calls != 3 || showAsset.DurationSeconds <= asset.DurationSeconds {
		t.Fatal("show didn't reuse utterances and add transition")
	}
	if len(segment.Turns) != 2 {
		t.Fatal("show transition modified the standalone segment")
	}
	newCast := append([]domain.Host{}, hosts...)
	newCast[0].Voice = "alloy"
	changed, err := m.RenderSegment(ctx, segment, newCast)
	if err != nil || changed.Key == asset.Key || tts.calls != 4 {
		t.Fatal("voice changes reused the wrong recording")
	}
}

func TestFailedOrInvalidSpeechNeverPublishesRecording(t *testing.T) {
	for _, name := range []string{"failed", "invalid", "unavailable", "canceled"} {
		t.Run(name, func(t *testing.T) {
			tts := &speech{failAt: 2, invalid: name == "invalid"}
			var provider providers.SpeechProvider = tts
			if name == "unavailable" {
				provider = providers.DisabledSpeech{}
			}
			m := &audio.Manager{Dir: t.TempDir(), Speech: provider}
			hosts := domain.DefaultChannel().Hosts
			segment := domain.Segment{ID: "s", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "First"}, {HostID: hosts[1].ID, Text: "Second"}}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if name == "canceled" {
				cancel()
			}
			if _, err := m.RenderSegment(ctx, segment, hosts); err == nil {
				t.Fatal("bad speech accepted")
			}
			if _, err := m.SegmentAsset(segment, hosts); !errors.Is(err, audio.ErrNotReady) {
				t.Fatal("partial recording published")
			}
			for _, suffix := range []string{".wav", ".mp4"} {
				paths, _ := filepath.Glob(filepath.Join(m.Dir, "*"+suffix))
				if len(paths) > 0 {
					t.Fatal("partial playable audio remained")
				}
			}
		})
	}
}

type conversationSpeech struct {
	turns, conversations int
	fail                 bool
}

func (s *conversationSpeech) Info() providers.Info {
	return providers.Info{Name: "dialogue-fixture", Mode: "generated"}
}
func (s *conversationSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	s.turns++
	return providers.Audio{}, errors.New("individual turn synthesis should not be used")
}
func (s *conversationSpeech) SynthesizeDialogue(_ context.Context, r providers.DialogueSpeechRequest) (providers.Audio, error) {
	s.conversations++
	if s.fail {
		return providers.Audio{}, errors.New("conversation generation failed")
	}
	return providers.Audio{PCM: make([]byte, len(r.Turns)*4800), SampleRate: 24000, Channels: 1}, nil
}

func TestWholeConversationAudioIsSharedAcrossSegmentsBridgesAndShows(t *testing.T) {
	ctx := context.Background()
	provider := &conversationSpeech{}
	m := &audio.Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "conversation", Turns: []domain.Turn{{HostID: "mara", Text: "A sourced fact."}, {HostID: "jules", Text: "A useful question?"}}}
	standalone, err := m.RenderSegment(ctx, segment, hosts)
	if err != nil {
		t.Fatal(err)
	}
	show := domain.Show{ID: "edition", Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID, BridgeAfter: []domain.Turn{{HostID: "mara", Text: "Next story."}}}, {Position: 1, SegmentID: segment.ID}}}
	assembled, err := m.RenderShow(ctx, show, reader{segment}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	bridge := domain.Segment{ID: domain.Hash("bridge", show.ID, "0"), Turns: show.Items[0].BridgeAfter}
	if _, err := m.RenderSegment(ctx, bridge, hosts); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RenderShow(ctx, show, reader{segment}, hosts); err != nil {
		t.Fatal(err)
	}
	if provider.conversations != 2 || provider.turns != 0 || assembled.DurationSeconds != 2*standalone.DurationSeconds+0.1 {
		t.Fatal("show re-synthesized cached dialogue or used separate turn generation")
	}
	changed := append([]domain.Host{}, hosts...)
	changed[0].Delivery = "A more relaxed host."
	if _, err := m.RenderSegment(ctx, segment, changed); err != nil || provider.conversations != 3 {
		t.Fatal("delivery change reused the old recording")
	}
	segment.ID = "same-conversation-new-publication"
	if _, err := m.RenderSegment(ctx, segment, hosts); err != nil || provider.conversations != 3 {
		t.Fatal("identical final speech input was purchased again", err)
	}
	provider.fail = true
	segment.ID = "failed-conversation"
	segment.Turns[0].Text = "A separate, uncached sourced fact."
	if _, err := m.RenderSegment(ctx, segment, hosts); err == nil {
		t.Fatal("provider failure was swallowed")
	}
	if _, err := m.SegmentAsset(segment, hosts); !errors.Is(err, audio.ErrNotReady) {
		t.Fatal("failed conversation published a recording")
	}
}
