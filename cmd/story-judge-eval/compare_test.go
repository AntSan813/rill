package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/research/storyjudgeeval"
)

func TestJudgeCompareUsesFixtureAnswers(t *testing.T) {
	root := t.TempDir()
	storiesData, _ := os.ReadFile("testdata/stories.json")
	stories, err := storyjudgeeval.LoadStories(storiesData)
	if err != nil {
		t.Fatal(err)
	}
	a := storyjudgeeval.Report{Version: 1, DryRun: true, PromptVersion: "station-story-judge-v5", Stories: stories, Ratings: map[string]string{}}
	for _, story := range stories {
		a.Ratings[story.ID] = story.ID
		a.Observations = append(a.Observations, storyjudgeeval.Observation{ID: story.ID, Judgment: &domain.StoryJudgment{Fit: true, Weight: "segment", Kind: "news", Reason: "Synthetic fixture."}})
	}
	aData, _ := json.Marshal(a)
	var b storyjudgeeval.Report
	json.Unmarshal(aData, &b)
	b.PromptVersion = "station-story-judge-v6"
	b.JudgeAirtime = map[string]string{"news": "mention", "event_promotion": "skip"}
	for _, observation := range b.Observations {
		observation.Judgment.Weight = observation.ID
		if observation.ID == "skip" {
			observation.Judgment.Kind = "event_promotion"
		} else if observation.ID != "mention" {
			observation.Judgment.Reason = "Usually mention here; the concrete reporting needs this treatment."
		}
	}
	bData, _ := json.Marshal(b)
	aPath, bPath := filepath.Join(root, "a.json"), filepath.Join(root, "b.json")
	for path, raw := range map[string][]byte{aPath: aData, bPath: bData} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(root, "comparison")
	args := []string{"-mode", "judge-compare", "-a", aPath, "-b", bPath, "-out", out}
	var output bytes.Buffer
	if err := run(context.Background(), args, &output); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(out, "comparison.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report storyjudgeeval.Comparison
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if report.A.AnswersSHA256 != storyjudgeeval.Digest(aData) || report.B.AnswersSHA256 != storyjudgeeval.Digest(bData) || report.A.Statistics.ExactMatches != 1 || report.B.Statistics.ExactMatches != 4 || report.B.Overrides.Adherence == nil || *report.B.Overrides.Adherence != 1 || report.B.Overrides.ExplainedDeviations != 2 || report.WeightTransitions["segment"]["deep"] != 1 {
		t.Fatalf("fixture comparison omitted metrics: %+v", report)
	}
	for _, file := range []string{"comparison.json", "report.md"} {
		info, err := os.Stat(filepath.Join(out, file))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("comparison output permissions: %s, %v", file, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatal("read-only comparison opened a usage ledger")
	}
	for _, text := range []string{"synthetic", "25.0% (1/4)", "100.0% (4/4)", "Weight transition matrix"} {
		if !strings.Contains(output.String(), text) {
			t.Fatalf("comparison omitted %q", text)
		}
	}
	if err := run(context.Background(), args, &output); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal("comparison overwrote prior artifacts", err)
	}
}

func TestJudgeCompareRejectsMissingArgumentsWithoutCreatingOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "comparison")
	var output bytes.Buffer
	if err := run(context.Background(), []string{"-mode", "judge-compare", "-out", out}, &output); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Fatal("missing comparison inputs were accepted", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("invalid comparison created artifacts")
	}
}
