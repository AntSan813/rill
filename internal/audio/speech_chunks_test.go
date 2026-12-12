package audio_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type chunkSpeech struct {
	requests []providers.DialogueSpeechRequest
	failAt   int
	rates    []int
	seconds  []int
	identity string
}

func (s *chunkSpeech) Info() providers.Info {
	return providers.Info{Name: "chunk-fixture", Model: s.identity, Mode: "generated"}
}

func (s *chunkSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return providers.Audio{}, errors.New("dialogue must not use individual turn synthesis")
}

func (s *chunkSpeech) SynthesizeDialogue(_ context.Context, request providers.DialogueSpeechRequest) (providers.Audio, error) {
	s.requests = append(s.requests, request)
	call := len(s.requests)
	if call == s.failAt {
		return providers.Audio{}, errors.New("fixture rate limited")
	}
	rate := 16000 // WAV preserves these fixture samples exactly through publication.
	if call <= len(s.rates) {
		rate = s.rates[call-1]
	}
	pcm := chunkPCM(request.Turns)
	if call <= len(s.seconds) {
		pcm = make([]byte, rate*2*s.seconds[call-1])
	}
	return providers.Audio{PCM: pcm, SampleRate: rate, Channels: 1}, nil
}

func chunkPCM(turns []domain.Turn) []byte {
	var pcm []byte
	for _, turn := range turns {
		pcm = append(pcm, bytes.Repeat([]byte{turn.Text[0], 0}, 20)...)
	}
	return pcm
}

func chunkTurns(words ...int) []domain.Turn {
	turns := make([]domain.Turn, len(words))
	for i, count := range words {
		turns[i] = domain.Turn{HostID: []string{"mara", "jules"}[i%2], Text: strings.TrimSpace(strings.Repeat(fmt.Sprintf("word%d ", i), count))}
		// Keep the leading sample marker distinct so order is observable.
		turns[i].Text = string(rune('a'+i)) + turns[i].Text[1:]
	}
	return turns
}

func storedPCM(t *testing.T, asset audio.Asset) []byte {
	t.Helper()
	raw, err := os.ReadFile(asset.Path)
	if err != nil {
		t.Fatal(err)
	}
	part, err := providers.DecodeWAV(raw)
	if err != nil {
		t.Fatal(err)
	}
	return part.PCM
}

func TestDialogueSpeechKeepsSingleRequestAtOrBelowChunkLimit(t *testing.T) {
	for _, words := range []int{440, 600} {
		t.Run(fmt.Sprint(words), func(t *testing.T) {
			speech := &chunkSpeech{}
			manager := &audio.Manager{Dir: t.TempDir(), Speech: speech}
			hosts := domain.DefaultChannel().Hosts
			turns := chunkTurns(words/2, words-words/2)
			segment := domain.Segment{ID: "single-request", Turns: turns}
			asset, err := manager.RenderSegment(context.Background(), segment, hosts)
			if err != nil {
				t.Fatal(err)
			}
			if len(speech.requests) != 1 || !reflect.DeepEqual(speech.requests[0], providers.DialogueSpeechRequest{Turns: turns, Hosts: hosts}) {
				t.Fatalf("existing single-request path changed: %#v", speech.requests)
			}
			if !bytes.Equal(storedPCM(t, asset), chunkPCM(turns)) {
				t.Fatal("single-request PCM changed")
			}
		})
	}
}

func TestDialogueSpeechChunksOnTurnsAndConcatenatesInOrder(t *testing.T) {
	speech := &chunkSpeech{}
	manager := &audio.Manager{Dir: t.TempDir(), Speech: speech}
	hosts := domain.DefaultChannel().Hosts
	turns := chunkTurns(250, 250, 250, 250, 250, 250) // 1,500 words; three complete pairs.
	asset, err := manager.RenderSegment(context.Background(), domain.Segment{ID: "long", Turns: turns}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 3 {
		t.Fatalf("1,500-word script made %d requests; want three turn-aligned chunks", len(speech.requests))
	}
	for i, request := range speech.requests {
		if !reflect.DeepEqual(request, providers.DialogueSpeechRequest{Turns: turns[i*2 : i*2+2], Hosts: hosts}) {
			t.Fatalf("chunk %d changed its turns, order or saved cast", i+1)
		}
	}
	if !bytes.Equal(storedPCM(t, asset), chunkPCM(turns)) {
		t.Fatal("chunk PCM was reordered or an artificial gap was inserted")
	}
}

func TestDialogueSpeechChunkFailureRetryKeepsPaidChunks(t *testing.T) {
	speech := &chunkSpeech{failAt: 3}
	dir := t.TempDir()
	manager := &audio.Manager{Dir: dir, Speech: speech}
	hosts := domain.DefaultChannel().Hosts
	turns := chunkTurns(250, 250, 250, 250, 250, 250)
	segment := domain.Segment{ID: "retry-long", Turns: turns}
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err == nil {
		t.Fatal("third-chunk failure should prevent segment publication")
	}
	if len(speech.requests) != 3 {
		t.Fatalf("failure occurred after %d requests; want three", len(speech.requests))
	}
	if _, err := manager.SegmentAsset(segment, hosts); !errors.Is(err, audio.ErrNotReady) {
		t.Fatalf("failed recording became playable: %v", err)
	}
	// Restarting the manager proves the successful chunks survive outside memory.
	manager = &audio.Manager{Dir: dir, Speech: speech}
	asset, err := manager.RenderSegment(context.Background(), segment, hosts)
	if err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 4 || !reflect.DeepEqual(speech.requests[3].Turns, turns[4:]) {
		t.Fatalf("retry bought successful chunks again: %d requests", len(speech.requests))
	}
	if !bytes.Equal(storedPCM(t, asset), chunkPCM(turns)) {
		t.Fatal("retried chunk did not retain the exact preceding PCM")
	}
}

func TestDialogueSpeechChunksRejectMixedSampleRates(t *testing.T) {
	speech := &chunkSpeech{rates: []int{16000, 22050}}
	manager := &audio.Manager{Dir: t.TempDir(), Speech: speech}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "mixed-rate", Turns: chunkTurns(400, 400)}
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err == nil || !strings.Contains(err.Error(), "inconsistent audio formats") {
		t.Fatalf("mixed chunk sample rates were accepted: %v", err)
	}
	if _, err := manager.SegmentAsset(segment, hosts); !errors.Is(err, audio.ErrNotReady) {
		t.Fatalf("mixed-rate recording became playable: %v", err)
	}
}

func TestDialogueSpeechOversizeTurnIsItsOwnChunk(t *testing.T) {
	speech := &chunkSpeech{}
	manager := &audio.Manager{Dir: t.TempDir(), Speech: speech}
	hosts := domain.DefaultChannel().Hosts
	turns := chunkTurns(700, 100)
	if _, err := manager.RenderSegment(context.Background(), domain.Segment{ID: "oversize-turn", Turns: turns}, hosts); err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 2 || !reflect.DeepEqual(speech.requests[0].Turns, turns[:1]) || !reflect.DeepEqual(speech.requests[1].Turns, turns[1:]) {
		t.Fatal("an oversized turn was split or combined with another turn")
	}
}

func TestDialogueSpeechChunkCachePinsCastAndProvider(t *testing.T) {
	speech := &chunkSpeech{}
	manager := &audio.Manager{Dir: t.TempDir(), Speech: speech}
	hosts := domain.DefaultChannel().Hosts
	segment := domain.Segment{ID: "cache-identity", Turns: chunkTurns(400, 400)}
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err != nil {
		t.Fatal(err)
	}
	segment.ID = "same-immutable-dialogue"
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 2 {
		t.Fatal("another publication bought the same dialogue chunks again")
	}
	hosts[0].Delivery = "A different delivery."
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 4 {
		t.Fatal("changed cast reused the prior speech chunks")
	}
	speech.identity = "changed-model"
	if _, err := manager.RenderSegment(context.Background(), segment, hosts); err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) != 6 {
		t.Fatal("changed provider reused the prior speech chunks")
	}
}

func TestDialogueSpeechVoiceMapRetainsUnequalChunkTimingAfterRestart(t *testing.T) {
	for _, test := range []struct {
		name       string
		words      []int
		boundaries []float64
	}{
		{"one_turn_per_chunk", []int{400, 400}, []float64{0, 120, 300}},
		{"multiple_turns_per_chunk", []int{250, 250, 250, 250}, []float64{0, 60, 120, 210, 300}},
	} {
		t.Run(test.name, func(t *testing.T) {
			speech := &chunkSpeech{seconds: []int{120, 180}}
			dir := t.TempDir()
			manager := &audio.Manager{Dir: dir, Speech: speech}
			hosts := domain.DefaultChannel().Hosts
			// Equal text shares across the whole script put the chunk boundary at
			// 150 seconds. Actual provider responses place it at 120 seconds.
			turns := chunkTurns(test.words...)
			segment := domain.Segment{ID: "unequal-chunk-durations", Turns: turns}
			if _, err := manager.RenderSegment(context.Background(), segment, hosts); err != nil {
				t.Fatal(err)
			}
			if len(speech.requests) != 2 {
				t.Fatalf("got %d speech requests; want two turn-aligned chunks", len(speech.requests))
			}
			// Timings must survive process replacement and loading existing metadata;
			// an in-memory map alone cannot support cached recordings after rollout.
			manager = &audio.Manager{Dir: dir, Speech: speech}
			asset, err := manager.SegmentAsset(segment, hosts)
			if err != nil {
				t.Fatal(err)
			}
			value, err := manager.VoiceMap(asset, turns)
			if err != nil {
				t.Fatal(err)
			}
			if len(value.Turns) != len(turns) {
				t.Fatalf("voice map has %d turns, want %d", len(value.Turns), len(turns))
			}
			for i, span := range value.Turns {
				if span.HostID != turns[i].HostID || math.Abs(span.Start-test.boundaries[i]) > 0.05 || math.Abs(span.End-test.boundaries[i+1]) > 0.05 {
					t.Fatalf("speaker boundary %d lost measured chunk timing: got %+v, want %.3f–%.3f", i, span, test.boundaries[i], test.boundaries[i+1])
				}
			}
		})
	}
}
