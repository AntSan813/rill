package usage_test

import (
	"encoding/json"
	"testing"

	"github.com/AntSan813/rill/internal/usage"
)

func TestMoneyArithmeticIsExactAndRoundsUpOnce(t *testing.T) {
	for _, test := range []struct {
		name                  string
		tokens                usage.Tokens
		input, output, cached json.Number
		want                  usage.MicroUSD
	}{
		{"decimal_sum", usage.Tokens{Input: 3, Output: 1}, "0.1", "0.7", "0", 1},
		{"combined_rounding", usage.Tokens{Input: 1, Output: 1}, "0.1", "0.1", "0", 1},
		{"tiny_call", usage.Tokens{Input: 1}, "0.0000001", "0", "0", 1},
		{"cached_input", usage.Tokens{Input: 1000, CachedInput: 200, Output: 250}, "0.3", "2.5", "0.03", 871},
		{"explicit_free", usage.Tokens{Input: 1000, Output: 10}, "0", "0", "0", 0},
		{"large_exact_integer", usage.Tokens{Input: 900719925474}, "10000", "0", "0", 9007199254740000},
	} {
		t.Run(test.name, func(t *testing.T) {
			rate := &usage.Rate{Provider: "fixture", Model: "fixture", InputPerMillion: test.input, OutputPerMillion: test.output, CachedInputPerMillion: test.cached}
			cost := usage.CostMicroUSD(&test.tokens, rate)
			if cost == nil || *cost != test.want {
				t.Fatalf("cost %v, want %d", cost, test.want)
			}
		})
	}
	var rate usage.Rate
	if err := json.Unmarshal([]byte(`{"provider":"fixture","model":"fixture","input_per_million":0.1000000000000000001,"output_per_million":0,"cached_input_per_million":0}`), &rate); err != nil {
		t.Fatal(err)
	}
	if cost := usage.CostMicroUSD(&usage.Tokens{Input: 10}, &rate); cost == nil || *cost != 2 {
		t.Fatal("rate rounded through floating point", cost)
	}
}
