package editorial

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type matchingPromptFixture struct {
	HaikuSystem               string `json:"haiku_system"`
	MatcherCore               string `json:"matcher_core"`
	StoryMatchingInstructions string `json:"story_matching_instructions"`
	Example                   struct {
		NewItem      matchingItem    `json:"new_item"`
		EarlierItems []matchingItem  `json:"earlier_items"`
		State        string          `json:"state"`
		Schema       json.RawMessage `json:"schema"`
	} `json:"example"`
}

func readMatchingPrompt(t *testing.T) matchingPromptFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/story_matching/prompt.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture matchingPromptFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func matchingJSONEqual(t *testing.T, got any, want json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var actual, expected any
	if err := json.Unmarshal(raw, &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("JSON differs\ngot:  %s\nwant: %s", raw, want)
	}
}

func TestStoryMatchingPromptConformance(t *testing.T) {
	fixture := readMatchingPrompt(t)
	for name, pair := range map[string][2]string{
		"core":         {providers.MatcherCoreInstructions, fixture.MatcherCore},
		"instructions": {StoryMatchingInstructions, fixture.StoryMatchingInstructions},
		"haiku system": {providers.MatcherCoreInstructions + "\n\n" + StoryMatchingInstructions, fixture.HaikuSystem},
	} {
		t.Run(name, func(t *testing.T) {
			if pair[0] != pair[1] {
				t.Fatalf("prompt differs byte for byte\ngot:  %q\nwant: %q", pair[0], pair[1])
			}
		})
	}
}

func matchingExampleArticle(t *testing.T, item matchingItem, id string) domain.Article {
	t.Helper()
	at, err := time.Parse(matchingTimeLayout, item.PublishedAt)
	if err != nil {
		t.Fatal(err)
	}
	return domain.Article{ID: id, Publisher: item.Publisher, PublishedAt: at, Title: item.Title, Excerpt: item.Excerpt, URL: "https://fixture.example/" + id}
}

func TestStoryMatchingStateExample(t *testing.T) {
	fixture := readMatchingPrompt(t)
	article := matchingExampleArticle(t, fixture.Example.NewItem, "new-report")
	var stories []domain.Story
	for i, item := range fixture.Example.EarlierItems {
		report := matchingExampleArticle(t, item, fmt.Sprintf("report-%d", i+1))
		stories = append(stories, domain.Story{ID: fmt.Sprintf("story-%d", i+1), Sources: []domain.Article{report}})
	}
	state, candidates := buildMatchingState(article, stories)
	matchingJSONEqual(t, state, json.RawMessage(fixture.Example.State))
	for i, candidate := range candidates {
		if candidate.StoryID != stories[i].ID || candidate.ReportID != stories[i].Sources[0].ID {
			t.Fatalf("wrong candidate mapping: %+v", candidates)
		}
	}
}

func TestStoryMatchingStateShortlistOrder(t *testing.T) {
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	article := domain.Article{Title: "Atlas robotic surgery simulator launches", PublishedAt: at}
	stories := []domain.Story{
		{ID: "z", Title: "Atlas announces surgical robotics", LatestPublishedAt: at.Add(-time.Hour)},
		{ID: "a", Title: "Atlas robotic surgery simulator preview", LatestPublishedAt: at.Add(-2 * time.Hour)},
		{ID: "m", Title: "Atlas robotic surgical simulator review", LatestPublishedAt: at.Add(-3 * time.Hour)},
	}
	shortlist := curation.MatchCandidates(article, stories)
	if len(shortlist) != 3 {
		t.Fatalf("expected a three-story shortlist, got %+v", shortlist)
	}
	state, candidates := buildMatchingState(article, shortlist)
	for i, story := range shortlist {
		if candidates[i].StoryID != story.ID || state.EarlierItems[i].ID != fmt.Sprintf("C%d", i+1) || state.EarlierItems[i].Title != story.Title {
			t.Fatalf("shortlist order changed: state=%+v candidates=%+v", state, candidates)
		}
	}
}

func TestStoryMatchingStateRepresentative(t *testing.T) {
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	article := domain.Article{AcquisitionScope: "owner", Title: "Atlas robotic surgery simulator launches", PublishedAt: at}
	best := domain.Article{ID: "best", AcquisitionScope: article.AcquisitionScope, Title: article.Title, Publisher: "chosen", PublishedAt: at.Add(-2 * time.Hour)}
	for _, test := range []struct {
		name    string
		reports []domain.Article
		want    string
	}{
		{name: "highest title similarity", reports: []domain.Article{{ID: "newer", AcquisitionScope: "owner", Title: "Atlas announces a new study", PublishedAt: at}, best}, want: "best"},
		{name: "newest publication breaks similarity tie", reports: []domain.Article{best, {ID: "newer", AcquisitionScope: "owner", Title: best.Title, PublishedAt: at}}, want: "newer"},
		{name: "ID breaks publication tie", reports: []domain.Article{best, {ID: "a", AcquisitionScope: "owner", Title: best.Title, PublishedAt: best.PublishedAt}}, want: "a"},
		{name: "other scope is excluded", reports: []domain.Article{{ID: "foreign", AcquisitionScope: "other", Title: article.Title, PublishedAt: at}, best}, want: "best"},
		{name: "all foreign members fall back", reports: []domain.Article{{ID: "foreign", AcquisitionScope: "other", Title: article.Title, PublishedAt: at}}, want: ""},
		{name: "no members fall back", want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			story := domain.Story{ID: "story", Title: "Story fallback title", Summary: "Story fallback summary", LatestPublishedAt: at, Sources: test.reports}
			state, candidates := buildMatchingState(article, []domain.Story{story})
			if len(candidates) != 1 || candidates[0].ReportID != test.want {
				t.Fatalf("wrong representative: %+v", candidates)
			}
			if test.want == "" {
				if got := state.EarlierItems[0]; got.Publisher != "" || got.Title != story.Title || got.Excerpt != story.Summary || got.PublishedAt != "2026-10-20T12:00Z" {
					t.Fatalf("wrong story fallback: %+v", got)
				}
			} else {
				for _, report := range test.reports {
					if report.ID == test.want {
						want := matchingArticle(report)
						want.ID = "C1"
						if state.EarlierItems[0] != want {
							t.Fatalf("representative text changed: %+v != %+v", state.EarlierItems[0], want)
						}
					}
				}
			}
		})
	}
}

func TestStoryMatchingStateRuneLimitAndUTC(t *testing.T) {
	at := time.Date(2026, 10, 20, 10, 5, 59, 123, time.FixedZone("fixture", -4*60*60))
	article := domain.Article{ID: "hidden-new-report", URL: "https://not-sent.example/", Title: "Title", Excerpt: strings.Repeat("界", domain.StoryMatchExcerptLimit+1), PublishedAt: at}
	story := domain.Story{ID: "hidden-story", Title: "Fallback", Summary: strings.Repeat("😀", domain.StoryMatchExcerptLimit+1), LatestPublishedAt: at}
	state, _ := buildMatchingState(article, []domain.Story{story})
	if state.NewItem.ID != "" || state.NewItem.PublishedAt != "2026-10-20T14:05Z" || state.EarlierItems[0].PublishedAt != state.NewItem.PublishedAt {
		t.Fatalf("unexpected aliases or time: %+v", state)
	}
	if state.NewItem.Excerpt != strings.Repeat("界", domain.StoryMatchExcerptLimit) || state.EarlierItems[0].Excerpt != strings.Repeat("😀", domain.StoryMatchExcerptLimit) {
		t.Fatalf("excerpt was not cut at 400 runes: %+v", state)
	}
	raw, _ := json.Marshal(state)
	if strings.Contains(string(raw), article.ID) || strings.Contains(string(raw), article.URL) || strings.Contains(string(raw), story.ID) {
		t.Fatalf("internal identity or URL reached model state: %s", raw)
	}
}

func TestStoryMatchingSchema(t *testing.T) {
	fixture := readMatchingPrompt(t)
	matchingJSONEqual(t, matchingSchema(3), fixture.Example.Schema)
	for _, n := range []int{1, domain.StoryMatchCandidateLimit} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			var schema struct {
				Properties struct {
					Candidates struct {
						Required   []string                   `json:"required"`
						Properties map[string]json.RawMessage `json:"properties"`
					} `json:"candidates"`
				} `json:"properties"`
			}
			if err := json.Unmarshal(matchingSchema(n), &schema); err != nil {
				t.Fatal(err)
			}
			if len(schema.Properties.Candidates.Required) != n || len(schema.Properties.Candidates.Properties) != n {
				t.Fatalf("wrong schema candidate count: %+v", schema)
			}
			for i, key := range schema.Properties.Candidates.Required {
				if key != fmt.Sprintf("C%d", i+1) || schema.Properties.Candidates.Properties[key] == nil {
					t.Fatalf("missing ordered candidate key: %+v", schema)
				}
			}
		})
	}
}

type matchingReplayExpectation struct {
	Relations []string  `json:"rel"`
	P         []float64 `json:"p"`
	AttachK   int       `json:"attach_k"`
	AttachP   float64   `json:"attach_p"`
	NewFacts  bool      `json:"new_facts"`
}

func checkMatchingReplay(t *testing.T, answer matchingAnswer, expected matchingReplayExpectation) {
	t.Helper()
	if len(answer.Candidates) != len(expected.Relations) || len(answer.Candidates) != len(expected.P) {
		t.Fatalf("wrong candidate count: %+v", answer)
	}
	for i, candidate := range answer.Candidates {
		if candidate.Relation != expected.Relations[i] || candidate.PSameEvent == nil || *candidate.PSameEvent != expected.P[i] {
			t.Fatalf("candidate %d differs: %+v, expected %s at %v", i, candidate, expected.Relations[i], expected.P[i])
		}
	}
	best := curation.BestMatch(answer.Candidates)
	if best != expected.AttachK || *answer.Candidates[best].PSameEvent != expected.AttachP || answer.NewFacts != expected.NewFacts {
		t.Fatalf("normalised decision differs: best=%d answer=%+v expected=%+v", best, answer, expected)
	}
}

func readMatchingReplay(t *testing.T, name string, each func([]byte)) int {
	t.Helper()
	file, err := os.Open("testdata/story_matching/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	count := 0
	for scanner.Scan() {
		each(scanner.Bytes())
		count++
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestStoryMatchingHaikuReplayParity(t *testing.T) {
	longReasons := 0
	count := readMatchingReplay(t, "haiku_answers.jsonl", func(raw []byte) {
		var record struct {
			Key    string                    `json:"key"`
			N      int                       `json:"n"`
			Text   string                    `json:"text"`
			Expect matchingReplayExpectation `json:"expect"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		t.Run(record.Key, func(t *testing.T) {
			answer, err := parseHaikuMatch(json.RawMessage(record.Text), record.N)
			if err != nil {
				t.Fatal(err)
			}
			checkMatchingReplay(t, answer, record.Expect)
			var original struct {
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(record.Text), &original); err != nil {
				t.Fatal(err)
			}
			if utf8.RuneCountInString(original.Reason) > domain.StoryMatchReasonLimit {
				longReasons++
				if utf8.RuneCountInString(answer.Reason) != domain.StoryMatchReasonLimit {
					t.Fatalf("long reason was not shortened: %q", answer.Reason)
				}
			}
		})
	})
	if count != 31 || longReasons != 2 {
		t.Fatalf("expected 31 replay answers including two long reasons, got %d and %d", count, longReasons)
	}
}

const matchingValidHaiku = `{"candidates":{"C1":{"relation":"same_event","p_same_event":0.9}},"new_facts":false,"reason":"Both reports cover the same launch"}`

func TestStoryMatchingHaikuMalformedAnswers(t *testing.T) {
	for name, raw := range map[string]string{
		"missing candidate":    strings.Replace(matchingValidHaiku, `"C1"`, `"C2"`, 1),
		"unknown relation":     strings.Replace(matchingValidHaiku, `"same_event"`, `"same_topic"`, 1),
		"negative p":           strings.Replace(matchingValidHaiku, `0.9`, `-0.1`, 1),
		"p greater than one":   strings.Replace(matchingValidHaiku, `0.9`, `1.1`, 1),
		"NaN p":                strings.Replace(matchingValidHaiku, `0.9`, `NaN`, 1),
		"missing p":            strings.Replace(matchingValidHaiku, `,"p_same_event":0.9`, ``, 1),
		"null p":               strings.Replace(matchingValidHaiku, `0.9`, `null`, 1),
		"missing new facts":    strings.Replace(matchingValidHaiku, `"new_facts":false,`, ``, 1),
		"non boolean facts":    strings.Replace(matchingValidHaiku, `"new_facts":false`, `"new_facts":"false"`, 1),
		"null facts":           strings.Replace(matchingValidHaiku, `"new_facts":false`, `"new_facts":null`, 1),
		"missing reason":       strings.Replace(matchingValidHaiku, `,"reason":"Both reports cover the same launch"`, ``, 1),
		"null reason":          strings.Replace(matchingValidHaiku, `"reason":"Both reports cover the same launch"`, `"reason":null`, 1),
		"unknown field":        strings.Replace(matchingValidHaiku, `"reason":`, `"unknown":true,"reason":`, 1),
		"unknown nested field": strings.Replace(matchingValidHaiku, `"relation":`, `"unknown":true,"relation":`, 1),
		"trailing value":       matchingValidHaiku + ` true`,
		"trailing data":        matchingValidHaiku + ` nonsense`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseHaikuMatch(json.RawMessage(raw), 1); !errors.Is(err, providers.ErrMalformed) {
				t.Fatalf("malformed answer accepted: %s: %v", raw, err)
			}
		})
	}
}

func TestStoryMatchingHaikuLongReason(t *testing.T) {
	raw := strings.Replace(matchingValidHaiku, "Both reports cover the same launch", strings.Repeat("界", domain.StoryMatchExcerptLimit), 1)
	answer, err := parseHaikuMatch(json.RawMessage(raw), 1)
	if err != nil || answer.Reason != strings.Repeat("界", domain.StoryMatchReasonLimit) || answer.NewFacts {
		t.Fatalf("valid false flag or long reason was lost: %+v %v", answer, err)
	}
}

func TestStoryMatchingReasonDoesNotControlDecision(t *testing.T) {
	for _, reason := range []string{"", "placeholder", "REASON", "N/A", "None", "max_tokens", "output_limit", "I refuse"} {
		t.Run(reason, func(t *testing.T) {
			raw := strings.Replace(matchingValidHaiku, "Both reports cover the same launch", reason, 1)
			answer, err := parseHaikuMatch(json.RawMessage(raw), 1)
			if err != nil || len(answer.Candidates) != 1 || *answer.Candidates[0].PSameEvent != .9 {
				t.Fatal("reason text changed the structured decision", answer, err)
			}
		})
	}
}
