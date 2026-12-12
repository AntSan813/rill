package editorial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

var ErrTransitionInvalid = errors.New("unusable host segue")
var ErrTransitionUnavailable = errors.New("host segues unavailable")

const transitionPromptVersion = "contextual-host-segue-v2"
const transitionInstructions = "Write exactly one short, natural host segue into the entering conversation. Use this saved host ID and personality. Aim for 8–18 words; never exceed 24. Refer to a concrete topic from the entering title, optionally connecting it to the leaving topic. Use only the provided published context. Introduce the topic without stating or summarizing a factual result, making a new claim, or inventing a relationship. No freshness claims, breaking/latest/today language, recap or nothing-new announcements, recording references, generic filler, source attribution, greetings, speaker labels, stage directions or questions. Do not imply the listener heard earlier coverage. One plain sentence, spoken directly to the listener. Variant 0 favors a direct turn to the topic; variant 1 favors a brief topical connection only when the context supports one. If no connection is supported, simply turn to the entering topic. Return only the requested JSON object."

type TransitionContext struct {
	Title string `json:"title"`
	Words string `json:"published_words"`
}

// TransitionBrief contains only immutable published context, never current
// reporting, coverage labels or assumptions about what a listener has heard.
type TransitionBrief struct {
	From    TransitionContext `json:"leaving"`
	To      TransitionContext `json:"entering"`
	Host    domain.Host       `json:"host"`
	Variant int               `json:"variant"`
}

type TransitionPlan struct {
	Key                    string
	Brief                  TransitionBrief
	Cast                   []domain.Host
	Writer                 providers.Info
	InstructionFingerprint string
}

type TransitionDialogue struct {
	HostID string `json:"host_id"`
	Text   string `json:"text"`
}

func transitionContext(segment domain.Segment, ending bool) TransitionContext {
	words := ""
	if len(segment.Turns) > 0 {
		index := 0
		if ending {
			index = len(segment.Turns) - 1
		}
		text := []rune(segment.Turns[index].Text)
		if len(text) > 240 {
			text = text[:240]
		}
		words = string(text)
	}
	return TransitionContext{Title: segment.Title, Words: words}
}

// PlanTransition fixes the exact upcoming published cast and both provider
// identities before any paid work. Finite variants select one saved host each.
func (p *Producer) PlanTransition(channelID string, from, to domain.Segment, cast []domain.Host, variant int, speech providers.Info) (TransitionPlan, error) {
	return p.PlanTransitionContext(context.Background(), channelID, from, to, cast, variant, speech)
}

func (p *Producer) PlanTransitionContext(ctx context.Context, channelID string, from, to domain.Segment, cast []domain.Host, variant int, speech providers.Info) (TransitionPlan, error) {
	if variant < 0 || variant > 1 || from.ID == to.ID || strings.TrimSpace(from.Title) == "" || strings.TrimSpace(to.Title) == "" {
		return TransitionPlan{}, ErrTransitionInvalid
	}
	if len(cast) == 0 || len(cast) > 2 {
		return TransitionPlan{}, ErrTransitionUnavailable
	}
	seen := map[string]bool{}
	for _, host := range cast {
		if host.ID == "" || host.Voice == "" || seen[host.ID] {
			return TransitionPlan{}, ErrTransitionUnavailable
		}
		seen[host.ID] = true
	}
	writer := providers.Info{Name: "none", Mode: "unavailable"}
	if text := p.TextProviderFor(ctx, domain.RoleSegue); text != nil {
		writer = text.Info()
	}
	brief := TransitionBrief{From: transitionContext(from, true), To: transitionContext(to, false), Host: cast[variant%len(cast)], Variant: variant}
	key := domain.Hash(transitionPromptVersion, channelID, from.ID, to.ID, domain.JSONHash(from.Turns), domain.JSONHash(to.Turns), domain.JSONHash(brief), domain.JSONHash(cast), writer.Fingerprint(), speech.Fingerprint())
	additional := p.AdditionalInstructions(ctx, domain.RoleSegue)
	if additional != "" {
		key = domain.Hash(key, additional)
	}
	if effort := p.roleEffort(ctx, domain.RoleSegue); effort != "" {
		key = domain.Hash(key, "thinking-effort-v1", effort)
	}
	return TransitionPlan{Key: key, Brief: brief, Cast: append([]domain.Host{}, cast...), Writer: writer, InstructionFingerprint: p.roleSettingsFingerprint(ctx, domain.RoleSegue)}, nil
}

func (p *Producer) WriteTransition(ctx context.Context, plan TransitionPlan) (TransitionDialogue, error) {
	ctx = p.PinModels(ctx)
	writer := p.TextProviderFor(ctx, domain.RoleSegue)
	if writer == nil || plan.Writer.Mode != "generated" || writer.Info() != plan.Writer || plan.InstructionFingerprint != p.roleSettingsFingerprint(ctx, domain.RoleSegue) {
		return TransitionDialogue{}, ErrTransitionUnavailable
	}
	schema, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false,
		"required": []string{"host_id", "text"},
		"properties": map[string]any{
			"host_id": map[string]any{"type": "string", "enum": []string{plan.Brief.Host.ID}},
			"text":    map[string]any{"type": "string", "minLength": 1, "maxLength": 240},
		},
	})
	raw, err := writer.GenerateJSON(ctx, providers.JSONRequest{
		Task: "transition_dialogue", Schema: schema, Input: plan.Brief, MaxOutputTokens: 512,
		Instructions: transitionInstructions,
	})
	if err != nil {
		if errors.Is(err, providers.ErrMalformed) || errors.Is(err, providers.ErrRefusal) {
			return TransitionDialogue{}, fmt.Errorf("%w: provider rejected structured line", ErrTransitionInvalid)
		}
		return TransitionDialogue{}, err
	}
	if len(raw) > 4096 {
		return TransitionDialogue{}, ErrTransitionInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var line TransitionDialogue
	if err = decoder.Decode(&line); err != nil {
		return line, ErrTransitionInvalid
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return line, ErrTransitionInvalid
	}
	line.Text = strings.TrimSpace(line.Text)
	if err := validateTransition(line, plan.Brief); err != nil {
		return TransitionDialogue{}, err
	}
	return line, nil
}

var transitionWords = regexp.MustCompile(`[\p{L}\p{N}]+(?:['’][\p{L}]+)?`)
var transitionForbidden = regexp.MustCompile(`(?i)\b(breaking|latest|today|tonight|newly|recently|newest|recap|recording|recorded|nothing new|no updates|nothing has changed|already heard|previously covered|welcome back|stay tuned|just announced|just released|right now|reveals?|announces?|launched|confirms?|proves?|discovers?|released|breakthrough|revisit|again|improves?|increases?|reduces?|doubles?|triples?|beats?|wins?|succeeds?|fails?|which|because)\b`)
var transitionOrientation = regexp.MustCompile(`(?i)\b(turn(?:ing)?|mov(?:e|ing)|shift(?:ing)?|look(?:ing)?|focus(?:ing)?|explor(?:e|ing)|consider(?:ing)?|unpack(?:ing)?|discuss(?:ing)?|talk(?:ing)?|next|let['’]s|let us|speaking of|meanwhile|over to)\b`)

var transitionStopWords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "of": true, "for": true, "in": true, "on": true, "to": true, "at": true, "from": true, "with": true, "by": true, "about": true, "into": true,
	"we": true, "our": true, "you": true, "your": true, "it": true, "its": true, "this": true, "that": true, "is": true, "are": true, "as": true, "be": true, "has": true, "have": true, "will": true, "can": true,
	"next": true, "story": true, "stories": true, "report": true, "reports": true, "new": true, "turn": true, "turns": true, "move": true, "moving": true, "shift": true, "shifting": true, "let's": true, "let’s": true,
}

func validateTransition(line TransitionDialogue, brief TransitionBrief) error {
	words := transitionWords.FindAllString(strings.ToLower(line.Text), -1)
	if line.HostID != brief.Host.ID || len(words) < 8 || len(words) > 24 || len([]rune(line.Text)) > 240 || transitionForbidden.MatchString(line.Text) || !transitionOrientation.MatchString(line.Text) || strings.ContainsAny(line.Text, "\n\r[]{}<>:?\"") {
		return ErrTransitionInvalid
	}
	for _, char := range line.Text {
		if unicode.IsControl(char) {
			return ErrTransitionInvalid
		}
	}
	// Reject multiple sentences/markup rather than truncating potentially unsafe
	// speech. A provider line must actually name the entering published topic.
	if strings.Count(line.Text, ".")+strings.Count(line.Text, "!") > 1 {
		return ErrTransitionInvalid
	}
	topic := map[string]bool{}
	for _, token := range transitionWords.FindAllString(strings.ToLower(brief.To.Title), -1) {
		if !transitionStopWords[token] && len([]rune(token)) > 2 {
			topic[token] = true
		}
	}
	grounded := false
	context := strings.ToLower(brief.From.Title + " " + brief.From.Words + " " + brief.To.Title + " " + brief.To.Words)
	for _, word := range words {
		grounded = grounded || topic[word]
		if len(word) > 0 && unicode.IsDigit([]rune(word)[0]) && !strings.Contains(context, word) {
			return ErrTransitionInvalid
		}
	}
	if !grounded {
		return ErrTransitionInvalid
	}
	return nil
}
