package decisioneval

import (
	"bufio"
	"fmt"
	"regexp"
	"strings"
)

type Label struct {
	Worth     *bool `json:"worth"`
	Breaking  *bool `json:"breaking"`
	SameEvent *bool `json:"same_event"`
}

var headingKey = regexp.MustCompile(`(?i)^#{1,6}\s+([SP][0-9]{1,5})(?:\s|$)`)
var labelKey = regexp.MustCompile(`(?i)^([SP][0-9]{1,5})\s+`)
var checkbox = regexp.MustCompile(`^[-*+]\s+\[([xX]|[ \t]*)\]\s+(.+)$`)

func ParseLabels(data []byte) (map[string]Label, error) {
	type ticks struct{ seen, checked map[string]bool }
	items := map[string]*ticks{}
	scanner := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(string(data), "\ufeff")))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	current, fence := "", ""
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(text, "```") || strings.HasPrefix(text, "~~~") {
			marker := text[:3]
			if fence == "" {
				fence = marker
			} else if fence == marker {
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		plain := strings.NewReplacer("**", "", "__", "", "`", "").Replace(text)
		if strings.HasPrefix(plain, "#") {
			current = ""
			if match := headingKey.FindStringSubmatch(plain); match != nil {
				current = normalizeKey(match[1])
			}
			continue
		}
		if len(plain) < 2 || !strings.ContainsAny(plain[:1], "-*+") {
			continue
		}
		match := checkbox.FindStringSubmatch(plain)
		if match == nil {
			lower := strings.ToLower(plain)
			if strings.Contains(lower, "worth a segment") || strings.Contains(lower, "skip it") || strings.Contains(lower, "same event") || strings.Contains(lower, "breaking (play next)") || strings.Contains(lower, "different") {
				return nil, fmt.Errorf("labels line %d: use [ ] or [x] for a decision", line)
			}
			continue
		}
		key, name := current, strings.TrimSpace(match[2])
		if explicit := labelKey.FindStringSubmatch(name); explicit != nil {
			key, name = normalizeKey(explicit[1]), strings.TrimSpace(name[len(explicit[0]):])
		}
		name = strings.ToLower(strings.Join(strings.Fields(strings.TrimSuffix(name, ".")), " "))
		known := name == "worth a segment" || name == "skip it" || name == "breaking (play next)" || name == "same event" || name == "different"
		if !known {
			if key != "" {
				return nil, fmt.Errorf("labels line %d: unknown decision for %s", line, key)
			}
			continue
		}
		if key == "" || strings.HasPrefix(key, "S") && (name == "same event" || name == "different") || strings.HasPrefix(key, "P") && name != "same event" && name != "different" {
			return nil, fmt.Errorf("labels line %d: decision has no matching story or pair key", line)
		}
		if items[key] == nil {
			items[key] = &ticks{seen: map[string]bool{}, checked: map[string]bool{}}
		}
		if items[key].seen[name] {
			return nil, fmt.Errorf("labels line %d: duplicate %s decision", line, key)
		}
		items[key].seen[name], items[key].checked[name] = true, strings.EqualFold(match[1], "x")
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	labels := map[string]Label{}
	for key, item := range items {
		checked := item.checked
		if checked["worth a segment"] && checked["skip it"] || checked["same event"] && checked["different"] || checked["skip it"] && checked["breaking (play next)"] {
			return nil, fmt.Errorf("labels %s: conflicting ticks; select one answer", key)
		}
		label := Label{}
		if checked["worth a segment"] || checked["skip it"] {
			worth, breaking := checked["worth a segment"], checked["breaking (play next)"]
			label.Worth, label.Breaking = &worth, &breaking
		} else if checked["breaking (play next)"] {
			breaking := true
			label.Breaking = &breaking
		}
		if checked["same event"] || checked["different"] {
			same := checked["same event"]
			label.SameEvent = &same
		}
		labels[key] = label
	}
	return labels, nil
}

func ValidateLabels(d Dataset, labels map[string]Label) error {
	keys := map[string]bool{}
	for _, story := range d.Stories {
		keys[story.Key] = true
	}
	for _, pair := range d.Pairs {
		keys[pair.Key] = true
	}
	for key := range labels {
		if !keys[key] {
			return fmt.Errorf("label %s is absent from the dataset", key)
		}
	}
	return nil
}
