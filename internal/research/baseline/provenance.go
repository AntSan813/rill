package baseline

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type SourceHash struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type Provenance struct {
	GitHEAD       string       `json:"git_head"`
	CommitLimit   string       `json:"commit_limit"`
	GoVersion     string       `json:"go_version"`
	Platform      string       `json:"platform"`
	SourceSHA256  string       `json:"source_sha256"`
	Files         []SourceHash `json:"files"`
	ProviderCalls int          `json:"provider_calls"`
	Randomness    string       `json:"randomness"`
}

// CodeProvenance hashes the actual domain rules and this runner. The store file
// hash records the reviewed boundary, without asserting full store replay.
func CodeProvenance(root string) (Provenance, error) {
	result := Provenance{
		CommitLimit: "HEAD identifies the checkout; actual source hashes also cover uncommitted files.",
		GoVersion:   runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Files: []SourceHash{}, Randomness: "none; no providers, prompts or random seeds",
	}
	command := exec.Command("git", "rev-parse", "HEAD")
	command.Dir = root
	head, err := command.Output()
	if err != nil {
		return result, fmt.Errorf("record git checkout: %w", err)
	}
	result.GitHEAD = strings.TrimSpace(string(head))
	paths := []string{"go.mod", "internal/curation/curation.go", "internal/curation/developments.go", "internal/domain/types.go", "internal/domain/catalog.go", "internal/store/reports.go", "cmd/baseline/main.go"}
	files, err := filepath.Glob(filepath.Join(root, "internal/research/baseline/*.go"))
	if err != nil {
		return result, err
	}
	for _, path := range files {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return result, err
		}
		paths = append(paths, filepath.ToSlash(relative))
	}
	sort.Strings(paths)
	var manifest strings.Builder
	for _, path := range paths {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return result, fmt.Errorf("hash source %s: %w", path, err)
		}
		hash := SHA256(data)
		result.Files = append(result.Files, SourceHash{Path: path, SHA256: hash})
		fmt.Fprintf(&manifest, "%s\x00%s\n", path, hash)
	}
	result.SourceSHA256 = SHA256([]byte(manifest.String()))
	return result, nil
}
