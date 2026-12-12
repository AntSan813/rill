package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type spokenCapture struct{ texts []string }

func (*spokenCapture) Info() providers.Info {
	return providers.Info{Name: "spoken-fixture", Model: "speech", Mode: "generated"}
}
func (p *spokenCapture) Synthesize(_ context.Context, r providers.SpeechRequest) (providers.Audio, error) {
	p.texts = append(p.texts, r.Text)
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

type spokenDialogue struct {
	spokenCapture
	requests []providers.DialogueSpeechRequest
}

func (p *spokenDialogue) SynthesizeDialogue(_ context.Context, r providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.requests = append(p.requests, r)
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func TestSpokenTextReusesFinishedLegacyRecordings(t *testing.T) {
	ctx := context.Background()
	provider := &spokenCapture{}
	m := &Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "legacy", Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "$15 billion"}}}
	show := domain.Show{ID: "legacy-show"}
	// Derive the exact old-binary keys independently: the overlapping old server
	// must still find recordings newly written at these same publication keys.
	oldKeys := []string{
		domain.Hash("segment-audio-v2", segment.ID, domain.JSONHash(segment.Turns), domain.JSONHash(hosts), provider.Info().Fingerprint()),
		domain.Hash("show-audio-v2", show.ID, domain.JSONHash(hosts), provider.Info().Fingerprint()),
	}
	if segmentAudioKey(segment, hosts, provider.Info()) != oldKeys[0] || showAudioKey(show, hosts, provider.Info()) != oldKeys[1] {
		t.Fatal("publication keys broke rollback compatibility")
	}
	raw := WAV(providers.Audio{PCM: bytes.Repeat([]byte{1, 0}, 2400), SampleRate: 24000, Channels: 1})
	for _, key := range oldKeys {
		asset := Asset{Key: key, SampleRate: 24000, Channels: 1, DurationSeconds: .1, CreatedAt: time.Unix(1, 0).UTC(), Provider: provider.Info()}
		metadata, _ := json.Marshal(asset)
		if err := os.WriteFile(filepath.Join(m.Dir, key+".json"), metadata, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.Dir, key+".wav"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	segmentAsset, err := m.RenderSegment(ctx, segment, hosts)
	if err != nil {
		t.Fatal(err)
	}
	showAsset, err := m.RenderShow(ctx, show, nil, hosts)
	if err != nil {
		t.Fatal(err)
	}
	for i, asset := range []Asset{segmentAsset, showAsset} {
		if asset.Key != oldKeys[i] || !asset.CreatedAt.Equal(time.Unix(1, 0)) {
			t.Fatal("historical asset identity/time changed", asset)
		}
		got, err := os.ReadFile(asset.Path)
		if err != nil || !bytes.Equal(raw, got) {
			t.Fatal("historical audio changed", err)
		}
	}
	if len(provider.texts) != 0 {
		t.Fatal("cached legacy recording called a provider")
	}
}

func TestSpokenTextVersionsFinalInputAndIgnoresUnfinishedRawPCM(t *testing.T) {
	for _, mode := range []string{"turn", "dialogue", "chunks"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			hosts := domain.DefaultChannel().Hosts
			segment := domain.Segment{ID: mode, Turns: []domain.Turn{{HostID: hosts[0].ID, Text: "$15 billion"}}}
			if mode == "chunks" {
				segment.Turns[0].Text = strings.Repeat("context ", 610) + segment.Turns[0].Text
			}
			turnProvider := &spokenCapture{}
			dialogueProvider := &spokenDialogue{}
			var provider providers.SpeechProvider = turnProvider
			if mode != "turn" {
				provider = dialogueProvider
			}
			m := &Manager{Dir: t.TempDir(), Speech: provider}
			instructions := providers.SpeechStyle(hosts[0])
			oldKey := domain.Hash("speech-turn-v2", segment.Turns[0].Text, hosts[0].Voice, instructions, provider.Info().Fingerprint())
			if mode != "turn" {
				oldKey = domain.Hash("speech-chunk-v1", domain.JSONHash(segment.Turns), domain.JSONHash(hosts), provider.Info().Fingerprint())
			}
			if err := m.saveTurn(oldKey, providers.Audio{PCM: []byte{1, 0}, SampleRate: 24000, Channels: 1}); err != nil {
				t.Fatal(err)
			}
			asset, err := m.RenderSegment(ctx, segment, hosts)
			if err != nil {
				t.Fatal(err)
			}
			normalized := append([]domain.Turn(nil), segment.Turns...)
			normalized[0].Text = spokenText(normalized[0].Text)
			newKey := domain.Hash("speech-turn-v2", SpokenTextVersion, normalized[0].Text, hosts[0].Voice, instructions, provider.Info().Fingerprint())
			if mode == "turn" {
				if !reflect.DeepEqual(turnProvider.texts, []string{normalized[0].Text}) {
					t.Fatal("raw partial PCM reused", turnProvider.texts)
				}
			} else {
				newKey = domain.Hash("speech-chunk-v1", SpokenTextVersion, domain.JSONHash(normalized), domain.JSONHash(hosts), provider.Info().Fingerprint())
				if len(dialogueProvider.requests) != 1 || !reflect.DeepEqual(dialogueProvider.requests[0].Turns, normalized) {
					t.Fatal("raw partial PCM reused", dialogueProvider.requests)
				}
			}
			if newKey == oldKey {
				t.Fatal("speech input version did not affect fingerprint")
			}
			if _, err := m.loadTurn(newKey); err != nil {
				t.Fatal("missing versioned final-input cache", err)
			}
			// Interrupted publication can resume from normalized PCM without buying
			// speech again, for whole dialogue as well as turn/chunk providers.
			if err := os.Remove(filepath.Join(m.Dir, asset.Key+".json")); err != nil {
				t.Fatal(err)
			}
			m = &Manager{Dir: m.Dir, Speech: provider}
			if _, err := m.RenderSegment(ctx, segment, hosts); err != nil {
				t.Fatal(err)
			}
			if len(turnProvider.texts)+len(dialogueProvider.requests) != 1 {
				t.Fatal("versioned PCM was purchased twice")
			}
		})
	}
}

func TestSpokenTextKeepsAdmittedChunkBoundaries(t *testing.T) {
	provider := &spokenDialogue{}
	m := &Manager{Dir: t.TempDir(), Speech: provider}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "expansion", Turns: []domain.Turn{
		{HostID: hosts[0].ID, Text: strings.Repeat("$100 ", 200)},
		{HostID: hosts[1].ID, Text: strings.Repeat("$100 ", 200)},
		{HostID: hosts[0].ID, Text: strings.Repeat("$100 ", 201)},
	}}
	want := DialogueSpeechRequests(segment.Turns, DialogueChunksV1)
	asset, err := m.RenderSegment(context.Background(), segment, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(provider.requests) != want || want != 2 || len(provider.requests[0].Turns) != 2 || len(provider.requests[1].Turns) != 1 {
		t.Fatal("speech expansion changed admitted chunk grouping", provider.requests)
	}
	if len(asset.DialogueChunks) != 2 || asset.DialogueChunks[0].TurnEnd != 2 || asset.DialogueChunks[1].TurnStart != 2 {
		t.Fatal("caption turn timing changed", asset.DialogueChunks)
	}
	if provider.requests[0].Turns[0].Text != strings.Repeat("one hundred dollars ", 200) {
		t.Fatal("chunk did not receive normalized words")
	}
}
