package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/AntSan813/rill/internal/research/storyjudgeeval"
)

func runJudgeCompare(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("story-judge-eval -mode judge-compare", flag.ContinueOnError)
	flags.SetOutput(output)
	aPath := flags.String("a", "", "baseline answers.json")
	bPath := flags.String("b", "", "candidate answers.json")
	out := flags.String("out", "", "new output directory for comparison.json and report.md")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *aPath == "" || *bPath == "" || *out == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: story-judge-eval -mode judge-compare -a answers.json -b answers.json -out directory")
	}
	aData, err := os.ReadFile(*aPath)
	if err != nil {
		return fmt.Errorf("A: %w", err)
	}
	bData, err := os.ReadFile(*bPath)
	if err != nil {
		return fmt.Errorf("B: %w", err)
	}
	var a, b storyjudgeeval.Report
	if err := json.Unmarshal(aData, &a); err != nil {
		return fmt.Errorf("A: %w", err)
	}
	if err := json.Unmarshal(bData, &b); err != nil {
		return fmt.Errorf("B: %w", err)
	}
	comparison, err := storyjudgeeval.Compare(a, b)
	if err != nil {
		return err
	}
	comparison.A.AnswersSHA256, comparison.B.AnswersSHA256 = storyjudgeeval.Digest(aData), storyjudgeeval.Digest(bData)
	raw, err := json.MarshalIndent(comparison, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0700); err != nil {
		return err
	}
	for _, name := range []string{"comparison.json", "report.md"} {
		if _, err := os.Stat(filepath.Join(*out, name)); err == nil {
			return fmt.Errorf("output already exists; choose a new directory")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	for _, file := range []struct {
		name string
		data []byte
	}{{"comparison.json", append(raw, '\n')}, {"report.md", []byte(comparison.Markdown())}} {
		f, err := os.OpenFile(filepath.Join(*out, file.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(file.data)
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	fmt.Fprint(output, comparison.Markdown())
	fmt.Fprintf(output, "\nWrote %s\n", filepath.Join(*out, "report.md"))
	return nil
}
