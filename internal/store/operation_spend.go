package store

import (
	"context"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

type OperationSpend struct {
	Operation           string         `json:"operation"`
	SpentMicroUSD       usage.MicroUSD `json:"spent_microusd"`
	UnknownCostAttempts int64          `json:"unknown_cost_attempts"`
}

func operationSpendRows() []OperationSpend {
	rows := make([]OperationSpend, 0, len(domain.TextRoles())+1)
	for _, role := range domain.TextRoles() {
		rows = append(rows, OperationSpend{Operation: string(role)})
	}
	return append(rows, OperationSpend{Operation: "speech"})
}

// Stages stay intact in the ledger, including historical retries and auditions.
func operationForStage(stage string) string {
	switch stage {
	case "writer", "dialogue":
		return "writer"
	case "reviewer", "editorial_review":
		return "reviewer"
	case "grouping", "story_frame", "story_frame_review":
		return "grouping"
	case "segue", "transition_dialogue":
		return "segue"
	case "assistant", "station_setup":
		return "assistant"
	case "matcher", "story_matching":
		return "matcher"
	case "judge", "story_judge":
		return "judge"
	case "speech", "story_audio", "show_audio", "transition_audio", "voice_audition", "sponsor_spot":
		return "speech"
	}
	return ""
}

func addOperationSpend(rows []OperationSpend, event usage.Event) {
	operation := operationForStage(event.Stage)
	for i := range rows {
		if rows[i].Operation == operation {
			if charge := usage.ChargeMicroUSD(event); charge != nil {
				rows[i].SpentMicroUSD += *charge
			} else {
				rows[i].UnknownCostAttempts++
			}
			return
		}
	}
}

func (s *Store) OperationSpend(ctx context.Context) ([]OperationSpend, error) {
	report, err := s.ProductionReport(ctx)
	return report.Operations, err
}
