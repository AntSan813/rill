package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/AntSan813/rill/internal/research/baseline"
)

func TestCLIEmitsExecutedProvenanceAndUnlabeledResults(t *testing.T) {
	path := "../../testdata/research/synthetic.json"
	var output bytes.Buffer
	if err := run([]string{"-fixture", path, "-repo", "../.."}, &output); err != nil {
		t.Fatal(err)
	}
	var result baseline.Run
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if result.DatasetSHA256 != baseline.SHA256(data) || len(result.Code.GitHEAD) != 40 || len(result.Code.SourceSHA256) != 64 || len(result.Code.Files) == 0 {
		t.Fatal("CLI omitted actual dataset/code provenance")
	}
	if result.Code.ProviderCalls != 0 || result.AnnotationStatus != "unlabeled" || result.AnnotationEntries != 0 || len(result.Decisions) == 0 {
		t.Fatal("CLI manufactured provider evidence or human quality results")
	}
}
