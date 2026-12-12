package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type delayedSpeech struct {
	failure error
	calls   int
}

type delayedWriter struct{ calls int }

func (*delayedWriter) Info() providers.Info { return (providers.Preview{}).Info() }
func (w *delayedWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	if w.calls == 1 {
		return nil, &providers.RequestError{Status: 429, Transient: true, RetryAfter: 12750 * time.Millisecond}
	}
	return (providers.Preview{}).GenerateJSON(ctx, request)
}

func TestFiniteWritingRateLimitRetainsExactSelectionAndSafeRetryAdvice(t *testing.T) {
	s, h := setup(t, testSpeech{})
	writer := &delayedWriter{}
	s.Producer.Text = writer
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/writing-delay", Title: "AI researchers release a measured evaluation", Publisher: "Example", PublishedAt: now}}}, 200)
	path := "/v1/listeners/alice/stations/ai-tech/"
	selected := readSelection(t, request(t, h, "GET", path+"selection", nil, 200).Body.Bytes())
	body := map[string]any{"expected_coverage_id": selected.Selected.CoverageID}
	first := request(t, h, "POST", path+"prepare", body, 503)
	if first.Header().Get("Retry-After") != "13" || !strings.Contains(first.Body.String(), `"error":"provider_busy"`) {
		t.Fatal("writing rate limit lost advice", first.Body.String(), first.Header())
	}
	pending := readSelection(t, request(t, h, "GET", path+"selection", nil, 200).Body.Bytes())
	if pending.Selected == nil || pending.Selected.ScriptReady || pending.Selected.CoverageID != selected.Selected.CoverageID || writer.calls != 1 {
		t.Fatal("failed writing changed selection or published a script", pending)
	}
	request(t, h, "POST", path+"prepare", body, 200)
	if writer.calls != 2 {
		t.Fatal("writing retry did not resume the exact story", writer.calls)
	}
}

func (*delayedSpeech) Info() providers.Info {
	return providers.Info{Name: "fixture", Mode: "generated"}
}
func (s *delayedSpeech) Synthesize(_ context.Context, _ providers.SpeechRequest) (providers.Audio, error) {
	s.calls++
	if s.calls == 1 {
		return providers.Audio{}, s.failure
	}
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func (s *delayedSpeech) SynthesizeDialogue(ctx context.Context, _ providers.DialogueSpeechRequest) (providers.Audio, error) {
	return s.Synthesize(ctx, providers.SpeechRequest{})
}

func TestFiniteRecordingDelayRetainsScriptAndRetryAdvice(t *testing.T) {
	for _, value := range []struct {
		name    string
		failure error
		code    string
		delay   int
	}{
		{"429", &providers.RequestError{Status: 429, Transient: true, RetryAfter: 12750 * time.Millisecond}, "recording_delayed", 13},
		{"503", &providers.RequestError{Status: 503, Transient: true, RetryAfter: time.Hour}, "recording_delayed", 300},
		{"deadline", context.DeadlineExceeded, "recording_delayed", 3},
		{"permanent", &providers.RequestError{Status: 400}, "recording_failed", 0},
	} {
		t.Run(value.name, func(t *testing.T) {
			speech := &delayedSpeech{failure: value.failure}
			s, h := setup(t, speech)
			writer := &countingWriter{}
			s.Producer.Text = writer
			request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{{URL: "https://example.com/recording-delay", Title: "AI researchers release a measured evaluation", Publisher: "Example", PublishedAt: now}}}, 200)
			path := "/v1/listeners/alice/stations/ai-tech/"
			selected := readSelection(t, request(t, h, "GET", path+"selection", nil, 200).Body.Bytes())
			body := map[string]any{"expected_coverage_id": selected.Selected.CoverageID}
			first := request(t, h, "POST", path+"prepare", body, 200)
			var delayed struct {
				Candidate struct {
					AudioReady bool   `json:"audio_ready"`
					SegmentID  string `json:"segment_id"`
				} `json:"candidate"`
				Error struct {
					Code  string `json:"code"`
					Delay int    `json:"retry_after_seconds"`
				} `json:"preparation_error"`
			}
			if err := json.Unmarshal(first.Body.Bytes(), &delayed); err != nil {
				t.Fatal(err)
			}
			if delayed.Candidate.AudioReady || delayed.Error.Code != value.code || delayed.Error.Delay != value.delay || writer.calls.Load() != 1 {
				t.Fatal("delay classification or advice lost", first.Body.String())
			}
			if value.delay == 0 && first.Header().Get("Retry-After") != "" {
				t.Fatal("permanent failure advertised automatic retry")
			}
			second := request(t, h, "POST", path+"prepare", body, 200)
			var ready struct {
				Candidate struct {
					AudioReady bool   `json:"audio_ready"`
					SegmentID  string `json:"segment_id"`
				} `json:"candidate"`
			}
			if err := json.Unmarshal(second.Body.Bytes(), &ready); err != nil {
				t.Fatal(err)
			}
			if !ready.Candidate.AudioReady || ready.Candidate.SegmentID != delayed.Candidate.SegmentID || writer.calls.Load() != 1 || speech.calls != 2 {
				t.Fatal("retry rewrote the exact conversation", second.Body.String())
			}
		})
	}
}
