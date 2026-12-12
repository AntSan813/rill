package editorial

import (
	"fmt"
	"strings"
)

func evidenceWords(count int) string {
	// Unique tokens for deterministic budget checks, not editorial examples.
	tokens := make([]string, count)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("fixture%d", i)
	}
	return strings.Join(tokens, " ") + "."
}
