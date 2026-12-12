package audio

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SpokenTextVersion identifies deterministic speech input, never published text.
// Bump it when pronunciation rules change; finished publication assets stay pinned.
const SpokenTextVersion = "spoken-numbers-v3"

// Avoid overflow and speculative names above the supported trillion groups.
const maxSpokenIntegerDigits = 15

// Bound digit-by-digit speech while retaining precise reported decimal amounts.
const maxSpokenFractionDigits = 15

// Cap speech for one complete expression; over-limit expressions stay intact.
const maxSpokenExpressionBytes = 512

// Match unicode.IsSpace, including line breaks, throughout expression scanning
// and validation so formatting cannot expose a convertible numeric prefix.
const spokenWhitespace = `\t-\r\x{0085}\pZ`
const spokenSpace = `[` + spokenWhitespace + `]`
const spokenNumber = `(?:[0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.[0-9]+)?`
const spokenScale = `(?i:thousand|million|billion|trillion)|mn|bn|tn|[kKmMbBT]`
const spokenCurrency = `US\$|\$|€|£`
const spokenPercent = `(?:` + spokenSpace + `*%|` + spokenSpace + `+(?i:percent))`
const spokenRange = `(?i:to)|–|-`

var currencyText = regexp.MustCompile(`^(` + spokenCurrency + `)` + spokenSpace + `*(` + spokenNumber + `)(` + spokenSpace + `*(?:` + spokenScale + `))?(?:` + spokenSpace + `*(` + spokenRange + `)` + spokenSpace + `*(` + spokenCurrency + `)?` + spokenSpace + `*(` + spokenNumber + `)(` + spokenSpace + `*(?:` + spokenScale + `))?)?$`)
var percentText = regexp.MustCompile(`^(` + spokenNumber + `)(` + spokenPercent + `)?(?:` + spokenSpace + `*(` + spokenRange + `)` + spokenSpace + `*(` + spokenNumber + `)(` + spokenPercent + `)?)?$`)

// Unsupported currencies and signs belong to the envelope too, so a range
// cannot lose its second endpoint merely because that endpoint is unsupported.
const spokenCurrencyEnvelope = `(?:[A-Za-z]{1,3})?\p{Sc}`

var spokenCurrencyPrefix = regexp.MustCompile(`^(?:` + spokenCurrencyEnvelope + `)`)
var spokenStart = regexp.MustCompile(`(?:[+−-]` + spokenSpace + `*)?(?:` + spokenCurrencyEnvelope + `|\pN|[.,]\pN)`)

// Recognize a wider numeric envelope than we can speak. Fractions, malformed
// decimals and space grouping must fail as a whole, including in either range
// endpoint, rather than exposing a supported prefix or suffix for conversion.
var spokenNumericEnvelope = regexp.MustCompile(`^[+−-]?(?:\pN+|[.,]\pN+)(?:(?:[.,/⁄'’]|` + spokenSpace + `+|` + spokenSpace + `*[/⁄]` + spokenSpace + `*)\pN+)*`)

// Extent recognition includes unsupported scale families and regional names or
// abbreviations. Only the strict grammar above decides which units we can speak.
var spokenUnitEnvelope = regexp.MustCompile(`^(?i:(?:[a-z]+(?:illion|illiard)|hundred|thousand|lakh|lac|crore|arab|kharab|neel|nil|padma|shankh)s?|mn|bn|tn|cr|[klmbt]|percent)$`)

// Locate opaque tokens before looking for numbers. Skip candidates starting
// inside them; check other overlaps after finding the full expression.
// Compact currency ranges and complete amount envelopes are exempt, including
// unsupported scales that must be rejected as whole expressions. Ticker and
// identifier forms such as $0700.HK are not.
var spokenOpaqueTokens = regexp.MustCompile(`((?i:[a-z][a-z0-9+.-]*://|www\.|(?:[a-z0-9-]+\.)+[a-z]{2,}[/?#])[^` + spokenWhitespace + `<>"“”]*)|[\pL\pM\pN_$€£%]+(?:[._/@+\\=-][\pL\pM\pN_$€£%]+)*`)

func spokenProtectedSpans(text string) [][2]int {
	var spans [][2]int
	for _, match := range spokenOpaqueTokens.FindAllStringSubmatchIndex(text, -1) {
		token := text[match[0]:match[1]]
		if match[2] < 0 {
			if !strings.ContainsAny(token, "$€£%") || currencyText.MatchString(token) {
				continue
			}
			if spokenAmountEnd(token, 0) == len(token) {
				continue
			}
			if !strings.ContainsFunc(token, func(r rune) bool {
				return unicode.IsLetter(r) || unicode.IsMark(r) || r == '_'
			}) {
				continue
			}
		}
		spans = append(spans, [2]int{match[0], match[1]})
	}
	return spans
}

// Call only after the complete expression passes supported grammar. A token
// beginning at its textual percent unit can contain a hyphenated range, as in
// "15 percent-20%". Other opaque tokens, or tokens extending past the complete
// expression, remain protected (including "to20%" and "percent-20%_label").
func spokenExpressionProtected(text string, start, end int, spans [][2]int) bool {
	for _, span := range spans {
		if span[0] >= end {
			break
		}
		if span[0] <= start || span[1] > end || !strings.EqualFold(text[span[0]:spokenWordEnd(text, span[0])], "percent") {
			return true
		}
	}
	return false
}

// spokenText changes only complete supported currency and percentage expressions.
// All matching uses original byte offsets; protected/unmatched bytes are copied.
func spokenText(text string) string {
	protected := spokenProtectedSpans(text)
	var out strings.Builder
	last, scan, protectedIndex := 0, 0, 0
	for scan < len(text) {
		match := spokenStart.FindStringIndex(text[scan:])
		if match == nil {
			break
		}
		start := scan + match[0]
		for protectedIndex < len(protected) && protected[protectedIndex][1] <= start {
			protectedIndex++
		}
		if protectedIndex < len(protected) && protected[protectedIndex][0] <= start {
			scan = protected[protectedIndex][1]
			continue
		}
		end := spokenExpressionEnd(text, start)
		if end == start {
			scan += match[1]
			continue
		}
		scan = end
		if !spokenBoundary(text, start, end) {
			continue
		}
		words, ok := spokenExpressionWords(text[start:end])
		if !ok || len(words) > maxSpokenExpressionBytes || spokenExpressionProtected(text, start, end, protected[protectedIndex:]) {
			continue
		}
		out.WriteString(text[last:start])
		out.WriteString(words)
		last = end
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

func spokenExpressionEnd(text string, start int) int {
	end := spokenAmountEnd(text, start)
	if end == start {
		return start
	}
	for {
		next := spokenSpaceEnd(text, end)
		if next == len(text) {
			return end
		}
		if r, size := utf8.DecodeRuneInString(text[next:]); strings.ContainsRune("-–/⁄+−", r) {
			next += size
		} else if next+2 <= len(text) && strings.EqualFold(text[next:next+2], "to") {
			next += 2
		} else {
			return end
		}
		next = spokenSpaceEnd(text, next)
		otherEnd := spokenAmountEnd(text, next)
		if otherEnd == next {
			return end
		}
		end = otherEnd
	}
}

func spokenAmountEnd(text string, start int) int {
	end := start
	if end < len(text) {
		if r, size := utf8.DecodeRuneInString(text[end:]); strings.ContainsRune("+−-", r) {
			end = spokenSpaceEnd(text, end+size)
		}
	}
	if prefix := spokenCurrencyPrefix.FindStringIndex(text[end:]); prefix != nil {
		end = spokenSpaceEnd(text, end+prefix[1])
	}
	match := spokenNumericEnvelope.FindStringIndex(text[end:])
	if match == nil {
		return start
	}
	end += match[1]
	// Read a complete word before recognizing scales. "more" and "monthly"
	// are prose, whereas attached forms such as "$15more" fail the boundary.
	for {
		unitStart := spokenSpaceEnd(text, end)
		wordEnd := spokenWordEnd(text, unitStart)
		if unitStart < len(text) && text[unitStart] == '%' {
			end = unitStart + 1
		} else if spokenUnitEnvelope.MatchString(text[unitStart:wordEnd]) {
			end = wordEnd
		} else {
			return end
		}
	}
}

func spokenSpaceEnd(text string, start int) int {
	for start < len(text) {
		r, size := utf8.DecodeRuneInString(text[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	return start
}

func spokenWordEnd(text string, start int) int {
	for start < len(text) {
		r, size := utf8.DecodeRuneInString(text[start:])
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && r != '_' {
			break
		}
		start += size
	}
	return start
}

func spokenExpressionWords(expression string) (string, bool) {
	if parts := currencyText.FindStringSubmatch(expression); parts != nil {
		return currencyWords(parts)
	}
	parts := percentText.FindStringSubmatch(expression)
	if parts == nil {
		return "", false
	}
	first, ok := decimalWords(parts[1])
	if parts[4] == "" {
		return first + " percent", ok && parts[2] != ""
	}
	second, otherOK := decimalWords(parts[4])
	return first + " to " + second + " percent", ok && otherOK && parts[5] != ""
}

func spokenBoundary(text string, start, end int) bool {
	if start > 0 {
		before, size := utf8.DecodeLastRuneInString(text[:start])
		if unicode.IsLetter(before) || unicode.IsNumber(before) || strings.ContainsRune("_$€£¥+-−/⁄", before) {
			return false
		}
		// Leading-dot decimals are outside the grammar; never read only their
		// tail (".5%" must not become ".five percent").
		if before == '.' || (before == ',' && start > size && text[start-size-1] >= '0' && text[start-size-1] <= '9') {
			return false
		}
	}
	if end < len(text) {
		after, _ := utf8.DecodeRuneInString(text[end:])
		if unicode.IsLetter(after) || unicode.IsNumber(after) || strings.ContainsRune("_%$€£/⁄", after) {
			return false
		}
		if (after == '.' || after == ',') && end+1 < len(text) && text[end+1] >= '0' && text[end+1] <= '9' {
			return false
		}
	}
	return true
}

func scaleWords(scale string) string {
	switch strings.ToLower(strings.TrimSpace(scale)) {
	case "k", "thousand":
		return "thousand"
	case "m", "mn", "million":
		return "million"
	case "b", "bn", "billion":
		return "billion"
	case "t", "tn", "trillion":
		return "trillion"
	}
	return ""
}

func currencyWords(parts []string) (string, bool) {
	unit := parts[1]
	if unit == "US$" {
		unit = "$"
	}
	scale := scaleWords(parts[3])
	if parts[6] == "" {
		return currencyAmount(parts[2], scale, unit)
	}
	otherUnit := parts[5]
	if otherUnit == "US$" {
		otherUnit = "$"
	}
	if otherUnit != "" && otherUnit != unit {
		return "", false
	}
	otherScale := scaleWords(parts[7])
	// A trailing scale applies to both endpoints. A leading-only scale is
	// ambiguous; leave the entire range alone instead of guessing its value.
	if scale != "" && otherScale == "" {
		return "", false
	}
	if scale == "" {
		scale = otherScale
	}
	first, okFirst := decimalWords(parts[2])
	second, okSecond := decimalWords(parts[6])
	if !okFirst || !okSecond {
		return "", false
	}
	if scale == otherScale {
		if scale != "" {
			second += " " + scale
		}
	} else {
		first += " " + scale
		second += " " + otherScale
	}
	_, plural, _, _ := currencyUnits(unit)
	return first + " to " + second + " " + plural, true
}

func currencyUnits(unit string) (string, string, string, string) {
	switch unit {
	case "€":
		return "euro", "euros", "cent", "cents"
	case "£":
		return "pound", "pounds", "penny", "pence"
	default:
		return "dollar", "dollars", "cent", "cents"
	}
}

func currencyAmount(amount, scale, unit string) (string, bool) {
	words, ok := decimalWords(amount)
	if !ok {
		return "", false
	}
	singular, plural, minorSingular, minorPlural := currencyUnits(unit)
	if scale != "" {
		return words + " " + scale + " " + plural, true
	}
	whole, fraction, _ := strings.Cut(strings.ReplaceAll(amount, ",", ""), ".")
	integer, _ := strconv.ParseUint(whole, 10, 64) // decimalWords already checked it.
	if len(fraction) > 2 {
		return words + " " + plural, true
	}
	minor := uint64(0)
	if fraction != "" {
		minor, _ = strconv.ParseUint((fraction + "0")[:2], 10, 64)
	}
	if integer == 1 {
		plural = singular
	}
	major := integerWords(integer) + " " + plural
	if minor == 0 {
		return major, true
	}
	if minor == 1 {
		minorPlural = minorSingular
	}
	cents := integerWords(minor) + " " + minorPlural
	if integer == 0 {
		return cents, true
	}
	return major + " and " + cents, true
}

func decimalWords(amount string) (string, bool) {
	whole, fraction, _ := strings.Cut(strings.ReplaceAll(amount, ",", ""), ".")
	if len(whole) > maxSpokenIntegerDigits || len(fraction) > maxSpokenFractionDigits {
		return "", false
	}
	integer, err := strconv.ParseUint(whole, 10, 64)
	if err != nil {
		return "", false
	}
	words := integerWords(integer)
	if fraction != "" {
		words += " point"
		for _, digit := range fraction {
			words += " " + smallNumberWords[digit-'0']
		}
	}
	return words, true
}

var smallNumberWords = [...]string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen"}
var tensNumberWords = [...]string{"", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"}

func integerWords(number uint64) string {
	for _, group := range []struct {
		value uint64
		name  string
	}{{1_000_000_000_000, "trillion"}, {1_000_000_000, "billion"}, {1_000_000, "million"}, {1_000, "thousand"}, {100, "hundred"}} {
		if number >= group.value {
			words := integerWords(number/group.value) + " " + group.name
			if remainder := number % group.value; remainder != 0 {
				words += " " + integerWords(remainder)
			}
			return words
		}
	}
	if number < 20 {
		return smallNumberWords[number]
	}
	words := tensNumberWords[number/10]
	if number%10 != 0 {
		words += "-" + smallNumberWords[number%10]
	}
	return words
}
