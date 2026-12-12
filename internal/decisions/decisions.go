// Package decisions defines bounded judgments independently of vendor protocols.
package decisions

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

type Kind string

const (
	YesNo  Kind = "yes_no"
	Choice Kind = "choice"
	Score  Kind = "score"
)

type Option struct {
	Value       string `json:"value"`
	Description string `json:"description"`
}

type Question struct {
	ID           string   `json:"id"`
	Kind         Kind     `json:"kind"`
	Instructions string   `json:"instructions"`
	Options      []Option `json:"options,omitempty"`
	Levels       []string `json:"levels,omitempty"` // Ordered from 1 to len(Levels).
}

type Request struct {
	Stage        string     `json:"stage"`
	Instructions string     `json:"instructions"`
	State        any        `json:"state"`
	Questions    []Question `json:"questions"`
}

type Answer struct {
	Kind          Kind               `json:"kind"`
	Yes           *bool              `json:"yes,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Score         *float64           `json:"score,omitempty"`
	Probability   *float64           `json:"probability"` // Probability of the selected answer, not necessarily calibrated.
	Confidence    *float64           `json:"confidence"`  // Vendor distribution confidence; distinct from probability.
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

type Result struct {
	Answers         map[string]Answer `json:"answers"`
	Usage           *usage.Tokens     `json:"usage"`
	ReportedCostUSD *float64          `json:"reported_cost_usd"`
}

type Provider interface {
	Info() domain.ProviderInfo
	Decide(context.Context, Request) (Result, error)
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (r Request) Validate() error {
	if !identifier.MatchString(r.Stage) || len(r.Instructions) > 4096 || len(r.Questions) < 1 || len(r.Questions) > 64 {
		return fmt.Errorf("decisions require a stage, bounded instructions and 1–64 questions")
	}
	state, err := json.Marshal(r.State)
	if err != nil || len(state) > 64<<10 || len(state) == 0 || !strings.ContainsRune("{[\"", rune(state[0])) {
		return fmt.Errorf("decision state must be a JSON object, array or string and at most 64 KiB")
	}
	seen := map[string]bool{}
	for _, q := range r.Questions {
		if !identifier.MatchString(q.ID) || seen[q.ID] || q.Instructions == "" || len(q.Instructions) > 2048 {
			return fmt.Errorf("decision questions require unique IDs and bounded instructions")
		}
		seen[q.ID] = true
		switch q.Kind {
		case YesNo:
			if len(q.Options) != 0 || len(q.Levels) != 0 {
				return fmt.Errorf("yes/no questions have no options or levels")
			}
		case Choice:
			if len(q.Options) < 2 || len(q.Options) > 255 || len(q.Levels) != 0 {
				return fmt.Errorf("choice questions require 2–255 options")
			}
			values := map[string]bool{}
			for _, option := range q.Options {
				if option.Value == "" || len(option.Value) > 128 || len(option.Description) > 2048 || values[option.Value] {
					return fmt.Errorf("choice options require unique bounded values")
				}
				values[option.Value] = true
			}
		case Score:
			if len(q.Levels) < 2 || len(q.Levels) > 10 || len(q.Options) != 0 {
				return fmt.Errorf("score questions require 2–10 ordered levels")
			}
			for _, level := range q.Levels {
				if level == "" || len(level) > 2048 {
					return fmt.Errorf("score levels require bounded descriptions")
				}
			}
		default:
			return fmt.Errorf("unknown decision kind %q", q.Kind)
		}
	}
	payload, err := json.Marshal(r)
	if err != nil || len(payload) > 128<<10 {
		return fmt.Errorf("decision request must be at most 128 KiB")
	}
	return nil
}

func UnitInterval(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 1
}

func (a Answer) Valid(q Question) bool {
	if a.Kind != q.Kind || a.Probability != nil && !UnitInterval(*a.Probability) || a.Confidence != nil && !UnitInterval(*a.Confidence) {
		return false
	}
	switch q.Kind {
	case YesNo:
		return a.Yes != nil && a.Choice == "" && a.Score == nil
	case Choice:
		if a.Yes != nil || a.Score != nil {
			return false
		}
		for _, option := range q.Options {
			if option.Value == a.Choice {
				return true
			}
		}
	case Score:
		return a.Yes == nil && a.Choice == "" && a.Score != nil && !math.IsNaN(*a.Score) && *a.Score >= 1 && *a.Score <= float64(len(q.Levels))
	}
	return false
}
