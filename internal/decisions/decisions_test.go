package decisions_test

import (
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/decisions"
)

func TestRequestBoundsBeforeDispatch(t *testing.T) {
	valid := decisions.Request{Stage: "decision_topic", State: "report", Questions: []decisions.Question{{ID: "topic", Kind: decisions.Choice, Instructions: "Choose a topic.", Options: []decisions.Option{{Value: "AI"}, {Value: "Research"}}}}}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		name   string
		change func(*decisions.Request)
	}{
		{"missing_stage", func(r *decisions.Request) { r.Stage = "" }},
		{"no_questions", func(r *decisions.Request) { r.Questions = nil }},
		{"large_state", func(r *decisions.Request) { r.State = strings.Repeat("x", 64<<10) }},
		{"null_state", func(r *decisions.Request) { r.State = nil }},
		{"numeric_state", func(r *decisions.Request) { r.State = 42 }},
		{"invalid_json", func(r *decisions.Request) { r.State = make(chan int) }},
		{"duplicate_question", func(r *decisions.Request) { r.Questions = append(r.Questions, r.Questions[0]) }},
		{"duplicate_option", func(r *decisions.Request) { r.Questions[0].Options[1].Value = "AI" }},
		{"no_rubric", func(r *decisions.Request) { r.Questions[0].Kind = decisions.Score; r.Questions[0].Options = nil }},
		{"unknown_kind", func(r *decisions.Request) { r.Questions[0].Kind = "free_text" }},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			r := valid
			r.Questions = append([]decisions.Question(nil), valid.Questions...)
			r.Questions[0].Options = append([]decisions.Option(nil), valid.Questions[0].Options...)
			fixture.change(&r)
			if r.Validate() == nil {
				t.Fatal("invalid request was accepted")
			}
		})
	}
}
