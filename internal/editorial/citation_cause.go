package editorial

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

const errUnknownCitation = providers.Rejection("dialogue cites an unknown source")

var inputFieldName = regexp.MustCompile(`^[a-z0-9_]+$`)

// unknownCitationCause says which input field supplied the first uncitable
// value, so the request log shows the confusion without echoing model output:
// the path holds only the input's own field names.
func unknownCitationCause(input any, turns []domain.Turn, citationIDs []string) providers.Rejection {
	cited, found := "", false
	for _, turn := range turns {
		for _, id := range turn.SourceIDs {
			if !found && !slices.Contains(citationIDs, id) {
				cited, found = id, true
			}
		}
	}
	raw, err := json.Marshal(input)
	var tree any
	if !found || err != nil || json.Unmarshal(raw, &tree) != nil {
		return errUnknownCitation
	}
	if path := fieldHolding(tree, cited, ""); path != "" {
		return providers.Rejection(string(errUnknownCitation) + " (it matches input field " + path + ")")
	}
	return errUnknownCitation + " (it appears nowhere in the input)"
}

func fieldHolding(node any, value, path string) string {
	switch node := node.(type) {
	case string:
		if node == value {
			return path
		}
	case []any:
		for _, item := range node {
			if found := fieldHolding(item, value, path); found != "" {
				return found
			}
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(node)) {
			name := key
			if !inputFieldName.MatchString(key) {
				name = "*"
			}
			if path != "" {
				name = path + "." + name
			}
			if found := fieldHolding(node[key], value, name); found != "" {
				return found
			}
		}
	}
	return ""
}
