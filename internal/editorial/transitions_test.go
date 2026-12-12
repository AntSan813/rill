package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

type transitionScriptWriter struct{ raw json.RawMessage }

func (p transitionScriptWriter) Info() providers.Info {
	return providers.Info{Name: "transition-fixture", Model: "json-line", Mode: "generated"}
}
func (p transitionScriptWriter) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	return p.raw, nil
}

func TestTransitionRejectsUngroundedFreshnessMalformedAndOversizedLines(t *testing.T) {
	cast := domain.DefaultChannel().Hosts
	from := domain.Segment{ID: "from", Title: "Model benchmarks compare inference methods", Turns: []domain.Turn{{Text: "The evaluation has limitations."}}}
	to := domain.Segment{ID: "to", Title: "University research explores robotics evaluation methods", Turns: []domain.Turn{{Text: "The paper discusses evaluation methods."}}}
	for _, fixture := range []struct {
		name, text, host, raw string
		valid                 bool
	}{
		{name: "contextual", text: "From benchmarks, we turn to university research and its practical questions.", valid: true},
		{name: "natural participle", text: "Moving from benchmarks to university research, let's explore practical questions.", valid: true},
		{name: "direct introduction", text: "Next, university research takes the conversation toward robotics evaluation methods.", valid: true},
		{name: "natural unpack", text: "Speaking of practical questions, let's unpack those university research methods.", valid: true},
		{name: "natural talk", text: "Let's talk about university research and those robotics evaluation methods.", valid: true},
		{name: "too short", text: "Next, university research."},
		{name: "too long", text: strings.Repeat("university research ", 20)},
		{name: "generic", text: "We turn to another story and see what comes next."},
		{name: "fabricated freshness", text: "The latest university research just released proves a robotics breakthrough today."},
		{name: "nothing new", text: "Nothing new in university research, so we revisit this familiar story."},
		{name: "recording reference", text: "Our university research recording continues with a look at practical questions."},
		{name: "fabricated number", text: "We turn to university research and its 99 robotics evaluation methods."},
		{name: "invented result", text: "We turn to university research which improves robotics evaluation performance substantially."},
		{name: "factual summary instead of segue", text: "University research examines robotics evaluation methods and their practical limitations."},
		{name: "question", text: "We turn to university research; what are the implications for robotics?"},
		{name: "stage direction", text: "[brightly] From benchmarks, we turn to university research and its practical questions."},
		{name: "multiple sentences", text: "We leave benchmarks. Now we turn to university research and practical questions."},
		{name: "foreign host", text: "From benchmarks, we turn to university research and its practical questions.", host: "guest"},
		{name: "wrong saved host", text: "From benchmarks, we turn to university research and its practical questions.", host: cast[1].ID},
		{name: "malformed", raw: `{"host_id":"mara","text":`},
		{name: "extra JSON", raw: `{"host_id":"mara","text":"From benchmarks, we turn to university research and its practical questions."} {}`},
		{name: "unknown property", raw: `{"host_id":"mara","text":"From benchmarks, we turn to university research and its practical questions.","pretend_reviewed":true}`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			raw := json.RawMessage(fixture.raw)
			if fixture.raw == "" {
				host := fixture.host
				if host == "" {
					host = cast[0].ID
				}
				raw, _ = json.Marshal(editorial.TransitionDialogue{HostID: host, Text: fixture.text})
			}
			producer := &editorial.Producer{Text: transitionScriptWriter{raw: raw}}
			plan, err := producer.PlanTransition("station", from, to, cast, 0, providers.Info{Name: "speech", Mode: "generated"})
			if err != nil {
				t.Fatal(err)
			}
			line, err := producer.WriteTransition(context.Background(), plan)
			if fixture.valid {
				if err != nil || line.Text != fixture.text || line.HostID != cast[0].ID {
					t.Fatal("valid contextual line was not retained", err)
				}
			} else if !errors.Is(err, editorial.ErrTransitionInvalid) {
				t.Fatal("unsafe line did not fall back to the local cue", err)
			}
		})
	}
}

func TestTransitionIdentityIncludesStationPairVariantPublishedCastAndProviders(t *testing.T) {
	cast := domain.DefaultChannel().Hosts
	producer := &editorial.Producer{Text: transitionScriptWriter{}}
	from := domain.Segment{ID: "from", Title: "Model benchmarks compare inference methods", Turns: []domain.Turn{{Text: "Published final words."}}}
	to := domain.Segment{ID: "to", Title: "University research explores robotics evaluation methods", Turns: []domain.Turn{{Text: "Published opening words."}}}
	speech := providers.Info{Name: "speech", Model: "v1", Mode: "generated"}
	base, err := producer.PlanTransition("station", from, to, cast, 0, speech)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"station", "pair", "variant", "cast", "speech"} {
		station, variant := "station", 0
		changedFrom, changedCast, changedSpeech := from, append([]domain.Host{}, cast...), speech
		switch change {
		case "station":
			station = "other"
		case "pair":
			changedFrom.ID = "other-from"
		case "variant":
			variant = 1
		case "cast":
			changedCast[0].Delivery = "Different published delivery."
		case "speech":
			changedSpeech.Model = "v2"
		}
		plan, err := producer.PlanTransition(station, changedFrom, to, changedCast, variant, changedSpeech)
		if err != nil || plan.Key == base.Key {
			t.Fatal("segue cache ignored identity change", change, err)
		}
	}
	preview := &editorial.Producer{Text: providers.Preview{}}
	previewPlan, err := preview.PlanTransition("station", from, to, cast, 0, speech)
	if err != nil || previewPlan.Key == base.Key {
		t.Fatal("writer identity was omitted")
	}
	if _, err = preview.WriteTransition(context.Background(), previewPlan); !errors.Is(err, editorial.ErrTransitionUnavailable) {
		t.Fatal("preview pretended to generate a host segue")
	}
}
