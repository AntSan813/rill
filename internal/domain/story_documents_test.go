package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStoryDocumentBoundsReferencesAndSafeSnapshot(t *testing.T) {
	content, err := NormalizeStoryDocumentContent(StoryDocumentContent{
		Title: "  A creator's evolving explanation  ", Markdown: "# Supported context\n\nReading material.",
		References: []Reference{{Title: "A cited source", URL: "https://example.com/source"}},
		Categories: []string{"  Research ", "Research", "Product"}, SourceIdentifier: "  private-pipeline-key  ",
	})
	if err != nil || content.Title != "A creator's evolving explanation" || content.Audience != "private" || len(content.Categories) != 2 || content.SourceIdentifier != "private-pipeline-key" || content.References[0].ID == "" {
		t.Fatal("normalization lost validation or defaults", content, err)
	}
	for _, change := range []func(*StoryDocumentContent){
		func(value *StoryDocumentContent) { value.Title = " " },
		func(value *StoryDocumentContent) { value.Markdown = strings.Repeat("é", 24001) },
		func(value *StoryDocumentContent) { value.Categories = []string{strings.Repeat("x", 81)} },
		func(value *StoryDocumentContent) { value.Audience = "public" },
		func(value *StoryDocumentContent) {
			value.References = []Reference{{Title: "Credential", URL: "https://example.com/ref?token=secret"}}
		},
	} {
		value := content
		change(&value)
		if _, err := NormalizeStoryDocumentContent(value); err == nil {
			t.Fatal("invalid document accepted", value)
		}
	}
	doc := StoryDocument{ID: "doc", OwnerID: "private-owner", OriginStationID: "private-origin", ExternalID: "private-external", Revision: 4, Content: content}
	snapshot := FreezeStoryDocument(doc)
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private-owner", "private-origin", "private-external", "private-pipeline-key", "origin_station_id", "external_id", "source_identifier", "audience"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("published reading content contains pipeline metadata", string(raw))
		}
	}
	doc.Content.References[0].Title = "Changed later"
	doc.Content.Categories[0] = "Changed later"
	if snapshot.References[0].Title != "A cited source" || snapshot.Categories[0] != "Research" {
		t.Fatal("freezing aliased mutable document slices")
	}
}

func TestCreatorStoryReferencesRequireExactDistinctRevisions(t *testing.T) {
	valid := CreatorContent{StoryReferences: []StoryDocumentReference{{DocumentID: "doc-a", Revision: 4}, {DocumentID: "doc-b", Revision: 2}}}
	if value, err := NormalizeCreatorContent(valid); err != nil || len(value.StoryReferences) != 2 {
		t.Fatal(value, err)
	}
	for _, refs := range [][]StoryDocumentReference{
		{{DocumentID: "doc", Revision: 0}},
		{{DocumentID: "", Revision: 1}},
		{{DocumentID: "doc", Revision: 1}, {DocumentID: "doc", Revision: 2}},
	} {
		if _, err := NormalizeCreatorContent(CreatorContent{StoryReferences: refs}); err == nil {
			t.Fatal("invalid or ambiguous exact story references accepted", refs)
		}
	}
}
