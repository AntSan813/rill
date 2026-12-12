package audio

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestSpokenText(t *testing.T) {
	for _, fixture := range []struct {
		name  string
		count int
	}{{"spoken-cases", 142}, {"spoken-production", 67}} {
		t.Run(fixture.name, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + fixture.name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var cases []struct{ Input, Expected, Category string }
			if err := json.Unmarshal(raw, &cases); err != nil {
				t.Fatal(err)
			}
			if len(cases) != fixture.count {
				t.Fatalf("fixture count: got %d, want %d", len(cases), fixture.count)
			}
			for i, tc := range cases {
				t.Run(fmt.Sprintf("%02d-%s", i+1, tc.Category), func(t *testing.T) {
					if got := spokenText(tc.Input); got != tc.Expected {
						t.Fatalf("%s\ngot:  %s\nwant: %s", tc.Input, got, tc.Expected)
					}
					if got := spokenText(tc.Expected); got != tc.Expected {
						t.Fatalf("normalization is not idempotent: %q", got)
					}
				})
			}
		})
	}
}

func TestSpokenEvalCasesUseAuthoritativeNormalization(t *testing.T) {
	raw, err := os.ReadFile("testdata/spoken-eval.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ ID, Original, Normalized string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 30 {
		t.Fatalf("got %d evaluation cases, want 30", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			if got := spokenText(tc.Original); got != tc.Normalized {
				t.Fatalf("harness uses stale normalization: %q; want %q", got, tc.Normalized)
			}
		})
	}
}

func TestSpokenTextAtomicExpressions(t *testing.T) {
	cases := []struct {
		name, input, want string
	}{
		{"narrow-space-review", "€1\u202f000", "€1\u202f000"},
		{"fraction-currency-review", "$3/4 million", "$3/4 million"},
		{"mixed-fraction-review", "3 1/2%", "3 1/2%"},
		{"space-currency", "$1 000", "$1 000"},
		{"nonbreaking-space-currency", "£1\u00a0000", "£1\u00a0000"},
		{"tab-currency", "$1\t000", "$1\t000"},
		{"thin-space-currency", "€1\u2009000", "€1\u2009000"},
		{"figure-space-currency", "$1\u2007000", "$1\u2007000"},
		{"thin-space-percent", "1\u2009000%", "1\u2009000%"},
		{"thin-space-scale", "$15\u2009million", "fifteen million dollars"},
		{"apostrophe-grouped-currency", "$1'000", "$1'000"},
		{"smart-apostrophe-grouped-currency", "$1’000", "$1’000"},
		{"apostrophe-grouped-percent", "1'000%", "1'000%"},
		{"apostrophe-range-endpoint", "$15 to $1'000", "$15 to $1'000"},
		{"narrow-space-percent", "1\u202f000%", "1\u202f000%"},
		{"space-percent", "1 000 percent", "1 000 percent"},
		{"fraction-percent", "3/4%", "3/4%"},
		{"spaced-fraction", "$3 / 4 million", "$3 / 4 million"},
		{"fraction-slash", "$3⁄4 million", "$3⁄4 million"},
		{"vulgar-fraction", "$3½ million", "$3½ million"},
		{"mixed-vulgar-fraction", "3 ½%", "3 ½%"},
		{"unsupported-first-range-endpoint", "$3/4 million-$5 million", "$3/4 million-$5 million"},
		{"unsupported-second-range-endpoint", "$3-$4/5 million", "$3-$4/5 million"},
		{"grouped-range-endpoint", "$1-$2\u202f000", "$1-$2\u202f000"},
		{"signed-currency-endpoint", "$15 to -$20", "$15 to -$20"},
		{"spaced-signed-currency-endpoint", "$15 to - $20", "$15 to - $20"},
		{"unsupported-currency-endpoint", "$15 to ¥20", "$15 to ¥20"},
		{"unsupported-currency-prefix-endpoint", "$15 to A$20", "$15 to A$20"},
		{"unsupported-currency-code-endpoint", "$15 to CAD$20", "$15 to CAD$20"},
		{"unsupported-currency-first-endpoint", "¥15 to $20", "¥15 to $20"},
		{"signed-first-endpoint", "-$15 to $20", "-$15 to $20"},
		{"positive-first-endpoint", "+ $15 to $20", "+ $15 to $20"},
		{"currency-ratio", "$3 / $4 million", "$3 / $4 million"},
		{"currency-sum", "$3+$4", "$3+$4"},
		{"unsupported-range-neighbours", "$15 to -$20; ¥15 to $20; $30", "$15 to -$20; ¥15 to $20; thirty dollars"},
		{"unsupported-percent-range-endpoint", "15%-20 1/2%", "15%-20 1/2%"},
		{"fraction-neighbours", "$3/4 million; $15; 3 1/2%; 20%", "$3/4 million; fifteen dollars; 3 1/2%; twenty percent"},
		{"grouped-neighbours", "€1\u202f000, €2,000, 1 000%, 2,000%", "€1\u202f000, two thousand euros, 1 000%, two thousand percent"},
		{"url-review", "https://example.com/?price=$15", "https://example.com/?price=$15"},
		{"ticker-review", "$0700.HK", "$0700.HK"},
		{"url-percent", "https://example.com/15%?price=$15&next=20%", "https://example.com/15%?price=$15&next=20%"},
		{"url-protocol-case", "HTTPS://example.com/?price=€15", "HTTPS://example.com/?price=€15"},
		{"url-www", "www.example.com/?price=£15", "www.example.com/?price=£15"},
		{"url-schemeless", "example.com/?price=$15", "example.com/?price=$15"},
		{"url-markdown", "[price](https://example.com/?price=$15) costs $20.", "[price](https://example.com/?price=$15) costs twenty dollars."},
		{"url-neighbours", "https://example.com/?price=$15 and $15, then 20%.", "https://example.com/?price=$15 and fifteen dollars, then twenty percent."},
		{"url-unicode-space-neighbour", "https://example.com/?price=$15\u202f$20", "https://example.com/?price=$15\u202ftwenty dollars"},
		{"ticker-neighbours", "$0700.HK costs $15; $15M is cash.", "$0700.HK costs fifteen dollars; fifteen million dollars is cash."},
		{"ticker-leading-letters", "$BRK.B and $0700.HK", "$BRK.B and $0700.HK"},
		{"identifier-prefix", "SKU-$15; item_20%; v3.7%", "SKU-$15; item_20%; v3.7%"},
		{"identifier-suffix", "$15_model; 20%_label; $15.A", "$15_model; 20%_label; $15.A"},
		{"identifier-path", "item/$15; user@15%; α$20", "item/$15; user@15%; α$20"},
		{"identifier-neighbours", "SKU-$15 costs $20, up 15%.", "SKU-$15 costs twenty dollars, up fifteen percent."},
		{"currency-range-identifier", "$15 to $20_model", "$15 to $20_model"},
		{"more-review", "It costs $15 more.", "It costs fifteen dollars more."},
		{"monthly-review", "It costs £300 monthly.", "It costs three hundred pounds monthly."},
		{"scale-prose-prefixes", "$15 millionaires, $20 billionaires, £300 thousandfold", "fifteen dollars millionaires, twenty dollars billionaires, three hundred pounds thousandfold"},
		{"scale-letter-prose", "$15 before, $15 today, $15 minimum, $15 kind", "fifteen dollars before, fifteen dollars today, fifteen dollars minimum, fifteen dollars kind"},
		{"scale-case", "$15 Million, $15 M, $15 mn", "fifteen million dollars, fifteen million dollars, fifteen million dollars"},
		{"attached-scale-prose", "$15more, $15monthly, $15millionaires", "$15more, $15monthly, $15millionaires"},
		{"unicode-scale-prose", "$15 millioné", "fifteen dollars millioné"},
		{"range-prose", "$15-$20 more; £300-400 monthly", "fifteen to twenty dollars more; three hundred to four hundred pounds monthly"},
		{"range-no-space-after-to", "$15 to20 million", "fifteen to twenty million dollars"},
		{"range-uppercase-to", "$15 TO $20 million", "fifteen to twenty million dollars"},
		{"range-compact-to", "$15to20M", "fifteen to twenty million dollars"},
		{"repeated-scales", "$15 million billion", "$15 million billion"},
		{"repeated-percent", "15%%; 20 percent percent", "15%%; 20 percent percent"},
		{"percent-range-review", "15%-20%", "fifteen to twenty percent"},
		{"percent-range-en-dash", "15%–20%", "fifteen to twenty percent"},
		{"percent-range-spaced", "15% - 20%", "fifteen to twenty percent"},
		{"percent-range-to", "15% to 20%", "fifteen to twenty percent"},
		// Opaque identifier tokens take precedence over range recognition.
		{"percent-range-protected-endpoint", "15% to20%", "15% to20%"},
		{"percent-range-protected-uppercase-endpoint", "15% TO20%", "15% TO20%"},
		{"percent-identifier", "to20%", "to20%"},
		{"percent-range-uppercase-to", "15% TO 20%", "fifteen to twenty percent"},
		{"percent-range-words", "15 percent-20 percent", "fifteen to twenty percent"},
		{"percent-range-mixed-unit", "15%-20 percent", "fifteen to twenty percent"},
		{"percent-range-trailing-unit", "15-20%", "fifteen to twenty percent"},
		{"percent-range-decimal", "6.5 to 7.5 percent", "six point five to seven point five percent"},
		{"percent-range-grouping", "1,000%-2,000%", "one thousand to two thousand percent"},
		{"percent-range-neighbours", "15%-20%, then 25% and $15.", "fifteen to twenty percent, then twenty-five percent and fifteen dollars."},
		{"negative-percent", "-20%; −20%; +20%", "-20%; −20%; +20%"},
		{"negative-range-endpoint", "15% to -20%", "15% to -20%"},
		{"three-endpoint-range", "15%-20%-25%", "15%-20%-25%"},
		{"currency-percent-mismatch", "$15-20%", "$15-20%"},
		{"percent-currency-mismatch", "15%-$20", "15%-$20"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := spokenText(tc.input); got != tc.want {
				t.Fatalf("input: %q\ngot:  %q\nwant: %q", tc.input, got, tc.want)
			}
			if got := spokenText(tc.want); got != tc.want {
				t.Fatalf("not idempotent: %q", got)
			}
		})
	}
}

func TestSpokenTextProtectedTokenNeighbours(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"url-newline-percent-review", "https://example.com/?price=$15\n20%", "https://example.com/?price=$15\ntwenty percent"},
		{"url-range-currency-review", "https://example.com/2026 to $20", "https://example.com/2026 to twenty dollars"},
		{"sku-range-currency-review", "SKU-15% to $20", "SKU-15% to twenty dollars"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := spokenText(tc.input); got != tc.want {
				t.Fatalf("input: %q\ngot:  %q\nwant: %q", tc.input, got, tc.want)
			}
			if got := spokenText(tc.want); got != tc.want {
				t.Fatalf("not idempotent: %q", got)
			}
		})
	}
	t.Run("grid", func(t *testing.T) {
		for _, token := range []struct{ name, text string }{
			{"url-currency", "https://example.com/?price=$15"},
			{"url-number", "https://example.com/2026"},
			{"url-percent", "https://example.com/15%"},
			{"url-uppercase", "HTTPS://example.com/?price=€15"},
			{"url-www", "www.example.com/2026"},
			{"url-schemeless", "example.com/2026"},
			{"sku-percent", "SKU-15%"},
			{"sku-currency", "SKU-$15"},
			{"identifier-prefix", "item_20%"},
			{"identifier-suffix", "$15_model"},
			{"identifier-address", "user@15%"},
			{"ticker", "$0700.HK"},
			{"percent-unit-token", "percent-20%"},
		} {
			for _, neighbour := range []struct{ name, input, want string }{
				{"range-currency", " to $20", " to twenty dollars"},
				{"range-percent", " to 20%", " to twenty percent"},
				{"newline-percent", "\n20%", "\ntwenty percent"},
				{"newline-currency", "\n$20", "\ntwenty dollars"},
				{"newline-currency-range", "\n$20-$25", "\ntwenty to twenty-five dollars"},
				{"newline-mixed-percent-range", "\n15 percent-20%", "\nfifteen to twenty percent"},
			} {
				t.Run(token.name+"/"+neighbour.name, func(t *testing.T) {
					// Normalize on both sides and after another protected token.
					input := "$5; " + token.text + neighbour.input + "; SKU-$30; 40%."
					want := "five dollars; " + token.text + neighbour.want + "; SKU-$30; forty percent."
					if got := spokenText(input); got != want {
						t.Fatalf("input: %q\ngot:  %q\nwant: %q", input, got, want)
					}
					if got := spokenText(want); got != want {
						t.Fatalf("not idempotent: %q", got)
					}
				})
			}
		}
	})
}

func TestSpokenTextExpansionBounds(t *testing.T) {
	fraction := strings.Repeat("7", maxSpokenFractionDigits)
	fractionWords := strings.TrimSpace(strings.Repeat("seven ", maxSpokenFractionDigits))
	for _, tc := range []struct{ input, want string }{
		{"$0." + fraction, "zero point " + fractionWords + " dollars"},
		{"0." + fraction + "%", "zero point " + fractionWords + " percent"},
		{"$0." + fraction + "7", "$0." + fraction + "7"},
		{"0." + fraction + "7%", "0." + fraction + "7%"},
		{"$1-$2." + fraction + "7", "$1-$2." + fraction + "7"},
		{"1." + fraction + "7%-2%", "1." + fraction + "7%-2%"},
		{"$1." + strings.Repeat("7", 4096) + "; $15", "$1." + strings.Repeat("7", 4096) + "; fifteen dollars"},
	} {
		t.Run(tc.input[:min(len(tc.input), 40)], func(t *testing.T) {
			if got := spokenText(tc.input); got != tc.want {
				t.Fatalf("got %q; want %q", got, tc.want)
			}
		})
	}
	large := "999,999,999,999,999." + fraction
	largeWords := "nine hundred ninety-nine trillion nine hundred ninety-nine billion nine hundred ninety-nine million nine hundred ninety-nine thousand nine hundred ninety-nine point " + fractionWords
	// Each endpoint is supported, but the complete range exceeds the output
	// bound. Neither endpoint may be spoken independently on rejection.
	if len(largeWords+" to "+largeWords+" percent") <= maxSpokenExpressionBytes {
		t.Fatal("range fixture no longer exercises the expanded-output bound")
	}
	for _, input := range []string{"$" + large + "-$" + large, large + "%-" + large + "%"} {
		if got := spokenText(input + "; $15"); got != input+"; fifteen dollars" {
			t.Fatalf("over-limit range partially converted: %q", got)
		}
	}
	if got := spokenText("$" + large); got != largeWords+" dollars" {
		t.Fatalf("supported endpoint below output bound rejected: %q", got)
	}
}

func TestSpokenTextCompleteExpressionExtent(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"newline-scale-review", "$15\nbillion", "fifteen billion dollars"},
		{"newline-range-scale-review", "$400 to $500\nmillion", "four hundred to five hundred million dollars"},
		{"newline-fraction-review", "$3\n/4 million", "$3\n/4 million"},
		{"quadrillion-review", "$1 quadrillion", "$1 quadrillion"},
		{"quadrillion-cents-review", "$0.50 quadrillion", "$0.50 quadrillion"},
		{"lakh-review", "$15 lakh", "$15 lakh"},
		{"mixed-percent-review", "15 percent-20%", "fifteen to twenty percent"},
		{"newline-fraction-denominator", "$3/\n4 million", "$3/\n4 million"},
		{"newline-mixed-fraction", "$3\n1/2 million", "$3\n1/2 million"},
		{"newline-percent-fraction", "3\n/4%", "3\n/4%"},
		{"newline-signed-endpoint", "$15 to\n-$20", "$15 to\n-$20"},
		{"newline-neighbours", "$3\n/4 million; $15\nbillion; $20\nmore.", "$3\n/4 million; fifteen billion dollars; twenty dollars\nmore."},
		{"unsupported-first-scale", "$1 quadrillion to $2 million", "$1 quadrillion to $2 million"},
		{"unsupported-second-scale", "$1 million to $2 crore", "$1 million to $2 crore"},
		{"unsupported-both-scales", "$1 lakh-$2 crore", "$1 lakh-$2 crore"},
		{"unsupported-attached-first-scale", "$1quadrillion to $2", "$1quadrillion to $2"},
		{"unsupported-attached-scale-neighbours", "$1quadrillion to $2; $3", "$1quadrillion to $2; three dollars"},
		{"unsupported-attached-regional-scale", "US$15crore to $20; $30", "US$15crore to $20; thirty dollars"},
		{"unsupported-attached-percent-scale", "15lakh% to 20%; 25%", "15lakh% to 20%; twenty-five percent"},
		{"unsupported-attached-fraction-scale", "$3/4million to $5; $6", "$3/4million to $5; six dollars"},
		{"unsupported-repeated-scale", "$1 thousand quadrillion", "$1 thousand quadrillion"},
		{"unsupported-percent-scale", "15 lakh%", "15 lakh%"},
		{"unsupported-percent-range-scale", "15%-20 crore%", "15%-20 crore%"},
		{"unsupported-scale-neighbours", "$1 quadrillion; $0.50; $15 lakh; $2 million; 20%", "$1 quadrillion; fifty cents; $15 lakh; two million dollars; twenty percent"},
		{"unsupported-scale-prose-prefixes", "$15 quadrillionaires; $15 lakhsomething; $15 crorewide", "fifteen dollars quadrillionaires; fifteen dollars lakhsomething; fifteen dollars crorewide"},
		{"regional-abbreviation-first-scale", "$15 cr to $20 million", "$15 cr to $20 million"},
		{"regional-abbreviation-second-scale", "$15-$20 L", "$15-$20 L"},
		{"regional-abbreviation-prose", "$15 credit; $15 later", "fifteen dollars credit; fifteen dollars later"},
		{"mixed-percent-uppercase", "15 PERCENT-20%", "fifteen to twenty percent"},
		{"mixed-percent-en-dash", "15 percent–20%", "fifteen to twenty percent"},
		{"mixed-percent-spaced", "15 percent -20%", "fifteen to twenty percent"},
		{"mixed-percent-decimal", "15 percent-20.5%", "fifteen to twenty point five percent"},
		{"mixed-percent-word-endpoint", "15 percent-20 percent", "fifteen to twenty percent"},
		{"mixed-percent-identifier-suffix", "15 percent-20%_label", "15 percent-20%_label"},
		{"mixed-percent-letter-suffix", "15 percent-20%foo", "15 percent-20%foo"},
		{"mixed-percent-path-suffix", "15 percent-20%/label", "15 percent-20%/label"},
		{"mixed-percent-identifier-prefix", "SKU-percent-20%", "SKU-percent-20%"},
		{"mixed-percent-without-number", "percent-20%", "percent-20%"},
		{"mixed-percent-three-endpoints", "15 percent-20%-25%", "15 percent-20%-25%"},
		{"mixed-percent-neighbours", "15 percent-20%; SKU-25%; 30%; $15", "fifteen to twenty percent; SKU-25%; thirty percent; fifteen dollars"},
	}
	for _, scale := range []string{
		"hundred", "hundreds", "thousands", "millions", "QUADRILLION", "quintillion",
		"sextillion", "decillion", "centillion", "quadrillions", "milliard", "billiard",
		"lakhs", "lac", "crore", "crores", "cr", "Cr", "l", "L", "arab", "kharab", "neel", "nil", "padma", "shankh",
	} {
		input := "$15 " + scale + " to $20; $30"
		cases = append(cases, struct{ name, input, want string }{"scale-" + scale, input, "$15 " + scale + " to $20; thirty dollars"})
	}
	for i, space := range []string{"\n", "\r\n", "\r", "\v", "\f", "\u0085", "\u2028", "\u2029"} {
		for _, tc := range []struct{ name, input, want string }{
			{"prefix", "$" + space + "15", "fifteen dollars"},
			{"scale", "$15" + space + "billion", "fifteen billion dollars"},
			{"range", "$400" + space + "to" + space + "$500" + space + "million", "four hundred to five hundred million dollars"},
			{"percent", "15" + space + "percent-20%", "fifteen to twenty percent"},
			{"fraction", "$3" + space + "/" + space + "4 million", "$3" + space + "/" + space + "4 million"},
			{"grouping", "$1" + space + "000", "$1" + space + "000"},
			{"unsupported", "$1" + space + "quadrillion to $2", "$1" + space + "quadrillion to $2"},
			{"prose", "$15" + space + "more; 20%", "fifteen dollars" + space + "more; twenty percent"},
			{"url", "https://example.com/?price=$15" + space + "$20", "https://example.com/?price=$15" + space + "twenty dollars"},
		} {
			tc.name = fmt.Sprintf("whitespace-%d-%s", i, tc.name)
			cases = append(cases, tc)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := spokenText(tc.input); got != tc.want {
				t.Fatalf("input: %q\ngot:  %q\nwant: %q", tc.input, got, tc.want)
			}
			if got := spokenText(tc.want); got != tc.want {
				t.Fatalf("not idempotent: %q", got)
			}
		})
	}
}
