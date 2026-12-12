package testutil

import (
	"encoding/json"
	"fmt"

	"github.com/AntSan813/rill/internal/domain"
)

func MatchAnswer(n, best int, p float64) json.RawMessage {
	candidates := map[string]any{}
	for i := 0; i < n; i++ {
		relation, probability := domain.RelationUnrelated, 0.02
		if i == best {
			relation, probability = domain.RelationSameEvent, p
		} else if best < 0 {
			probability = p
		}
		candidates[fmt.Sprintf("C%d", i+1)] = map[string]any{"relation": relation, "p_same_event": probability}
	}
	raw, _ := json.Marshal(map[string]any{"candidates": candidates, "new_facts": best >= 0, "reason": "Both reports describe the same named event"})
	return raw
}
