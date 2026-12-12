// Package decisioneval compares frozen decisions without changing production.
package decisioneval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Story struct {
	Key         string    `json:"key,omitempty"`
	Title       string    `json:"title"`
	Publisher   string    `json:"publisher"`
	Excerpt     string    `json:"excerpt"`
	URL         string    `json:"url"`
	PublishedAt time.Time `json:"published_at,omitzero"`
}

type Pair struct {
	Key string `json:"key"`
	A   Story  `json:"a"`
	B   Story  `json:"b"`
}

type Dataset struct {
	Source  string  `json:"source"`
	Stories []Story `json:"stories"`
	Pairs   []Pair  `json:"pairs"`
}

var itemKey = regexp.MustCompile(`(?i)^([SP])([0-9]{1,5})$`)

func normalizeKey(key string) string {
	match := itemKey.FindStringSubmatch(key)
	if match == nil {
		return ""
	}
	number, _ := strconv.Atoi(match[2])
	if number < 1 {
		return ""
	}
	return fmt.Sprintf("%s%02d", strings.ToUpper(match[1]), number)
}

func LoadDataset(data []byte) (Dataset, error) {
	var d Dataset
	if err := json.Unmarshal(data, &d); err != nil {
		return d, err
	}
	if len(d.Stories) == 0 || len(d.Pairs) == 0 || len(d.Stories) > 1000 || len(d.Pairs) > 1000 {
		return d, fmt.Errorf("dataset requires 1–1000 stories and pairs")
	}
	seen := map[string]bool{}
	valid := func(story Story) bool {
		return strings.TrimSpace(story.Title) != "" && len(story.Title)+len(story.Excerpt)+len(story.Publisher)+len(story.URL) <= 24000
	}
	for i, story := range d.Stories {
		key := normalizeKey(story.Key)
		if key == "" || !strings.HasPrefix(key, "S") || seen[key] || !valid(story) {
			return d, fmt.Errorf("invalid or duplicate story key %q", story.Key)
		}
		seen[key], d.Stories[i].Key = true, key
	}
	for i, pair := range d.Pairs {
		key := normalizeKey(pair.Key)
		if key == "" || !strings.HasPrefix(key, "P") || seen[key] || !valid(pair.A) || !valid(pair.B) {
			return d, fmt.Errorf("invalid or duplicate pair key %q", pair.Key)
		}
		seen[key], d.Pairs[i].Key = true, key
	}
	return d, nil
}
