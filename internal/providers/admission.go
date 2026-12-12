package providers

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/usage"
)

// Request content stays in the transport. Only numeric bounds reach the ledger.
func requestEstimate(path string, data []byte) usage.Tokens {
	var request struct {
		MaxOutput int64  `json:"max_output_tokens"`
		MaxTokens int64  `json:"max_tokens"`
		Input     string `json:"input"`
		Config    struct {
			MaxOutput  int64    `json:"maxOutputTokens"`
			Modalities []string `json:"responseModalities"`
		} `json:"generationConfig"`
		Contents []struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if json.Unmarshal(data, &request) != nil {
		return usage.Tokens{}
	}
	output := max(request.MaxOutput, request.MaxTokens, request.Config.MaxOutput)
	if path == "/alpha/decisions" {
		// Jev has no output-limit parameter and currently bills only input.
		// Retain a positive conservative bound for edited output rates too.
		output = 64 << 10
	}
	if path == "/audio/speech" || len(request.Config.Modalities) == 1 && request.Config.Modalities[0] == "AUDIO" {
		texts := []string{request.Input}
		for _, content := range request.Contents {
			for _, part := range content.Parts {
				texts = append(texts, part.Text)
			}
		}
		text := strings.Join(texts, " ")
		words := max(int64(len(strings.Fields(text))), (int64(utf8.RuneCountInString(text))+3)/4)
		if words > 0 {
			// See docs/production-controls.md for the speech safety assumptions.
			output = words*50 + 250
		}
	}
	return usage.Tokens{Input: int64(len(data)) + 256, Output: output}
}

// AdmissionReporter is required for generated adapters in controlled mode.
// A generic provider wrapper cannot see retries or guarantee pre-dispatch I/O.
type AdmissionReporter interface{ SetAdmissionGate(*usage.Gate) }

func ConfigureAdmission(provider interface{ Info() Info }, gate *usage.Gate) error {
	if provider.Info().Mode != "generated" {
		return nil
	}
	adapter, ok := underlyingProvider(provider).(AdmissionReporter)
	if !ok {
		return fmt.Errorf("generated provider %q has no pre-dispatch admission support", provider.Info().Name)
	}
	adapter.SetAdmissionGate(gate)
	return nil
}

func (p *GeminiText) SetAdmissionGate(gate *usage.Gate)     { p.transport.setAdmission(gate) }
func (p *GeminiSpeech) SetAdmissionGate(gate *usage.Gate)   { p.transport.setAdmission(gate) }
func (p *OpenAIText) SetAdmissionGate(gate *usage.Gate)     { p.transport.setAdmission(gate) }
func (p *CompatibleText) SetAdmissionGate(gate *usage.Gate) { p.transport.setAdmission(gate) }
func (p *OpenAISpeech) SetAdmissionGate(gate *usage.Gate)   { p.transport.setAdmission(gate) }

func (t *transport) setAdmission(gate *usage.Gate) {
	t.admission = gate
	if gate != nil {
		t.recorder = gate.Repository
	}
}
