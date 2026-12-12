package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestPublishedFullerEvidenceOmitsPrivateProvenanceWithoutMutatingSnapshot(t *testing.T) {
	clock := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	evidence := &domain.FullerEvidence{Status: "acquired", SourceID: "private-source", SourceVersion: 3, PolicySHA256: domain.SHA256Bytes([]byte("private policy")), URL: "https://news.example/story", CheckedAt: clock, AcquiredAt: clock, Extractor: "html-main-v1", Text: "Authorized published article text", ContentSHA256: domain.SHA256Bytes([]byte("body")), TextSHA256: domain.SHA256Bytes([]byte("Authorized published article text"))}
	articles := []domain.Article{{AcquisitionScope: "private-owner", FullerEvidence: evidence}}
	public := publishedArticles(articles)
	raw, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private-source", "private-owner", "source_id", "source_version", "policy_sha256"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("published evidence exposed private connector configuration", string(raw))
		}
	}
	if public[0].FullerEvidence.Text != evidence.Text || public[0].FullerEvidence.ContentSHA256 != evidence.ContentSHA256 || public[0].FullerEvidence.AcquiredAt != clock || articles[0].AcquisitionScope != "private-owner" || articles[0].FullerEvidence.SourceID != "private-source" {
		t.Fatal("projection dropped public evidence or changed stored snapshot")
	}
	if sourceTemplates([]domain.Source{{FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true, PermissionNote: "PRIVATE PERMISSION"}}})[0].FullerEvidence != nil {
		t.Fatal("source templates exposed private permission basis")
	}
}
