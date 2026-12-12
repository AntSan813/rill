package store_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

func storyDocumentContent(audience string) domain.StoryDocumentContent {
	return domain.StoryDocumentContent{
		Title: "A creator-maintained explanation", Markdown: "# Exact reading context\n\nA documented design choice.", Audience: audience,
		References: []domain.Reference{{Title: "Supporting source", URL: "https://example.com/support"}},
		Categories: []string{"Research"}, SourceIdentifier: "private-pipeline-identifier",
	}
}

func createStoryDocument(t *testing.T, db *store.Store, station domain.Channel, externalID, audience string) domain.StoryDocument {
	t.Helper()
	value, err := db.CreateStoryDocument(context.Background(), station.OwnerID, station.OwnerID, false, store.StoryDocumentCreateRequest{OriginStationID: station.ID, ExternalID: externalID, RequestID: "create-" + externalID, Content: storyDocumentContent(audience)}, now)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func creatorStationForOwner(t *testing.T, db *store.Store, id, owner string) domain.Channel {
	t.Helper()
	station := domain.DefaultChannel()
	station.ID, station.OwnerID, station.Visibility = id, owner, "community"
	station.PublicationMode, station.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	station.SourceIDs, station.TopicIDs = []string{}, []string{}
	value, err := db.CreateChannel(context.Background(), station)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestStoryDocumentOwnershipConflictAndExactRequestRetries(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "document-station")
	request := store.StoryDocumentCreateRequest{OriginStationID: station.ID, ExternalID: "upstream/story-1", RequestID: "create-story-1", Content: storyDocumentContent("private")}
	first, err := db.CreateStoryDocument(ctx, "alice", "alice", false, request, now)
	if err != nil || first.Revision != 1 || first.OwnerID != "alice" || first.OriginStationID != station.ID {
		t.Fatal(first, err)
	}
	for _, read := range []func() error{
		func() error { _, err := db.StoryDocument(ctx, "alice", first.ID, "bob", false); return err },
		func() error { _, err := db.StoryDocumentRevision(ctx, "alice", first.ID, 1, "bob", false); return err },
		func() error { _, err := db.StoryDocuments(ctx, "alice", "bob", false); return err },
		func() error { _, err := db.StoryDocument(ctx, "bob", first.ID, "bob", false); return err },
	} {
		if err := read(); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("private document access crossed owner", err)
		}
	}
	changedContent := first.Content
	changedContent.Markdown = "# Revised context\n\nA second exact revision."
	save := store.StoryDocumentSaveRequest{Revision: 1, RequestID: "save-story-1", Content: changedContent}
	second, err := db.SaveStoryDocument(ctx, "alice", first.ID, "alice", false, save, now.Add(time.Minute))
	if err != nil || second.Revision != 2 || second.ExternalID != first.ExternalID || second.OriginStationID != first.OriginStationID || !second.CreatedAt.Equal(first.CreatedAt) {
		t.Fatal(second, err)
	}
	if _, err := db.SaveStoryDocument(ctx, "alice", first.ID, "bob", false, save, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("another owner mutated document", err)
	}
	stale := save
	stale.RequestID = "different-stale-save"
	if _, err := db.SaveStoryDocument(ctx, "alice", first.ID, "alice", false, stale, now); !errors.Is(err, store.ErrStoryDocumentChanged) {
		t.Fatal("stale revision accepted", err)
	}
	createRetry, err := db.CreateStoryDocument(ctx, "alice", "alice", false, request, now.Add(time.Hour))
	if err != nil || domain.JSONHash(createRetry) != domain.JSONHash(first) {
		t.Fatal("create retry did not return original immutable receipt", createRetry, err)
	}
	saveRetry, err := db.SaveStoryDocument(ctx, "alice", first.ID, "alice", false, save, now.Add(time.Hour))
	if err != nil || domain.JSONHash(saveRetry) != domain.JSONHash(second) {
		t.Fatal("save retry did not return original immutable receipt", saveRetry, err)
	}
	request.Content.Markdown = "A different create payload"
	if _, err := db.CreateStoryDocument(ctx, "alice", "alice", false, request, now); !errors.Is(err, store.ErrStoryDocumentOperationChanged) {
		t.Fatal("create request reuse changed its result", err)
	}
	save.Content.Markdown = "A different save payload"
	if _, err := db.SaveStoryDocument(ctx, "alice", first.ID, "alice", false, save, now); !errors.Is(err, store.ErrStoryDocumentOperationChanged) {
		t.Fatal("save request reuse changed its result", err)
	}
	request.RequestID = "another-create-request"
	if _, err := db.CreateStoryDocument(ctx, "alice", "alice", false, request, now); !errors.Is(err, store.ErrStoryDocumentChanged) {
		t.Fatal("duplicate external identity minted another document", err)
	}
	old, err := db.StoryDocumentRevision(ctx, "alice", first.ID, 1, "alice", false)
	if err != nil || domain.JSONHash(old) != domain.JSONHash(first) {
		t.Fatal("immutable historical revision changed", old, err)
	}
	documents, err := db.StoryDocuments(ctx, "alice", "alice", false)
	if err != nil || len(documents) != 1 || documents[0].Revision != 2 {
		t.Fatal("document list lacks exact latest revision", documents, err)
	}
	if stories, err := db.Stories(ctx); err != nil || len(stories) != 0 {
		t.Fatal("reference document entered shared story acquisition", stories, err)
	}
	bob := creatorStationForOwner(t, db, "bob-document-station", "bob")
	other, err := db.CreateStoryDocument(ctx, "bob", "bob", false, store.StoryDocumentCreateRequest{OriginStationID: bob.ID, ExternalID: first.ExternalID, RequestID: "same-upstream-key-other-owner", Content: storyDocumentContent("private")}, now)
	if err != nil || other.ID == first.ID {
		t.Fatal("external identity collided across accounts", other, err)
	}
	bad := creatorContent()
	bad.StoryReferences = []domain.StoryDocumentReference{{DocumentID: first.ID, Revision: 1}}
	if _, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "bob-cannot-use-alice-document", StationID: bob.ID, Content: bad}, "bob", false, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("another owner attached a private library reference", err)
	}
}

func TestStoryDocumentConcurrentSaveJoinsOneExactReceipt(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "concurrent-documents")
	first := createStoryDocument(t, db, station, "concurrent-document", "private")
	content := first.Content
	content.Markdown = "Concurrent retry result"
	request := store.StoryDocumentSaveRequest{Revision: 1, RequestID: "same-save", Content: content}
	var wg sync.WaitGroup
	errors := make(chan error, 6)
	results := make(chan domain.StoryDocument, 6)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := db.SaveStoryDocument(ctx, "alice", first.ID, "alice", false, request, now.Add(time.Minute))
			errors <- err
			results <- value
		}()
	}
	wg.Wait()
	close(errors)
	close(results)
	for err := range errors {
		if err != nil {
			t.Fatal("concurrent exact retry failed", err)
		}
	}
	for value := range results {
		if value.Revision != 2 || value.ID != first.ID || value.Content.Markdown != content.Markdown {
			t.Fatal("retry minted another identity/revision", value)
		}
	}
}

func TestCreatorPublicationPinsStoryRevisionsAndEnforcesAudience(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "story-reference-publication")
	private := createStoryDocument(t, db, station, "private-context", "private")
	content := creatorContent()
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: private.ID, Revision: 1}}
	content.Turns[0].SourceIDs = []string{private.ID}
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "private-references-draft", StationID: station.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	request := store.CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "cannot-share-private", ChangeKind: "style", Audience: "community"}
	if _, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "on-air", false, request, now); !errors.Is(err, store.ErrCreatorInvalid) {
		t.Fatal("private exact reference was silently widened", err)
	}
	if pubs, err := db.StationPublications(ctx, station.ID); err != nil || len(pubs) != 0 {
		t.Fatal("rejected audience left a partial publication", pubs, err)
	}
	shared := createStoryDocument(t, db, station, "shared-context", "community")
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: shared.ID, Revision: 1}}
	content.Turns[0].SourceIDs = []string{shared.ID}
	draft, err = db.SaveCreatorDraft(ctx, station.ID, draft.ID, "alice", false, 1, content, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// Latest is now private. An explicitly community historical revision remains
	// authorized for this publication; access to its latest document stays private.
	later := shared.Content
	later.Audience, later.Markdown = "private", "Private later work must not replace the published reading."
	if _, err := db.SaveStoryDocument(ctx, "alice", shared.ID, "alice", false, store.StoryDocumentSaveRequest{Revision: 1, RequestID: "latest-is-private", Content: later}, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	request.Revision, request.RequestID = draft.Revision, "share-exact-original-revision"
	result, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "on-air", false, request, now.Add(3*time.Minute))
	if err != nil || len(result.Publication.StoryReferences) != 1 || len(result.Segment.StoryReferences) != 1 || result.Publication.StoryReferences[0].Revision != 1 || result.Publication.StoryReferences[0].Markdown != shared.Content.Markdown {
		t.Fatal("publication did not freeze exact authorized revision", result, err)
	}
	later.Markdown = "Another later edit"
	if _, err := db.SaveStoryDocument(ctx, "alice", shared.ID, "alice", false, store.StoryDocumentSaveRequest{Revision: 2, RequestID: "another-private-edit", Content: later}, now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	pub, err := db.Publication(ctx, station.ID, result.Publication.ID)
	if err != nil || domain.JSONHash(pub) != domain.JSONHash(result.Publication) {
		t.Fatal("later document edit mutated publication", pub, err)
	}
	segment, err := db.Segment(ctx, result.Segment.ID)
	if err != nil || domain.JSONHash(segment) != domain.JSONHash(result.Segment) {
		t.Fatal("later document edit mutated segment", segment, err)
	}
	if _, err := db.StoryDocument(ctx, "alice", shared.ID, "listener", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("publication granted latest private document access", err)
	}
}

func TestSharedStoryReferencesNeverExpandHeardCoverage(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "reference-completions")
	doc := createStoryDocument(t, db, station, "shared-reading", "community")
	publications := []store.CreatorPublishResult{}
	for i := range 2 {
		content := creatorContent()
		content.Title = fmt.Sprintf("A distinct authored discussion %d", i)
		content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: doc.ID, Revision: 1}}
		draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: fmt.Sprintf("reference-draft-%d", i), StationID: station.ID, Content: content}, "alice", false, now)
		if err != nil {
			t.Fatal(err)
		}
		pub, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: fmt.Sprintf("reference-publish-%d", i), ChangeKind: "style"}, now)
		if err != nil {
			t.Fatal(err)
		}
		publications = append(publications, pub)
	}
	first := publications[0]
	mapping, err := db.StationCoverage(ctx, station.ID, first.Segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompletePublication(ctx, "listener", "listener", false, exactRequest(mapping, "first-exact-occurrence"), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	updatedReading := doc.Content
	updatedReading.Markdown = "A later reference revision alone creates no new reporting coverage."
	if _, err := db.SaveStoryDocument(ctx, "alice", doc.ID, "alice", false, store.StoryDocumentSaveRequest{Revision: 1, RequestID: "new-reading-not-new-coverage", Content: updatedReading}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	firstDraft, err := db.CreatorDraft(ctx, station.ID, first.Publication.DraftID, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	firstDraft.Content.StoryReferences[0].Revision = 2
	firstDraft, err = db.SaveCreatorDraft(ctx, station.ID, firstDraft.ID, "alice", false, 1, firstDraft.Content, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	style, err := db.PublishCreatorDraft(ctx, station.ID, firstDraft.ID, "alice", "on-air", false, store.CreatorPublishRequest{Revision: 2, SettingsVersion: station.SettingsVersion, RequestID: "style-with-revised-reading", ChangeKind: "style"}, now.Add(time.Minute))
	if err != nil || style.Publication.Coverage() != first.Publication.Coverage() || !style.Publication.FirstEligibleAt.Equal(first.Publication.FirstEligibleAt) {
		t.Fatal("reference revision advanced style coverage/freshness", style, err)
	}
	heard, err := db.HeardCoverage(ctx, "listener", station.ID)
	if err != nil || len(heard) != 1 || !heard[mapping.CoverageID] {
		t.Fatal("reference completion fanned out", heard, err)
	}
	producer := editorial.Producer{Store: db, Channel: station}
	pool, err := producer.ListeningPool(ctx, "listener", false, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	selection := editorial.SelectListening(station, pool, editorial.ListeningOptions{Heard: heard}, now.Add(2*time.Minute))
	if selection.Selected == nil || selection.Selected.PublicationID != publications[1].Publication.ID {
		t.Fatal("overlapping reference suppressed distinct unheard segment", selection)
	}
	facts, err := db.CompletionFacts(ctx, "listener")
	if err != nil || len(facts) != 1 || facts[0].Coverage.StoryID != first.Segment.StoryID || facts[0].Coverage.StoryID == doc.ID {
		t.Fatal("document entered exact completion evidence", facts, err)
	}
}

func TestCreatorDraftClientIdentityAndSaveReceipts(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	station := creatorStationFixture(t, db, "upstream-drafts")
	input := domain.CreatorDraft{StationID: station.ID, Content: creatorContent()}
	first, err := db.CreateCreatorDraftWithRequest(ctx, input, "alice", false, "upstream/segment", "create-upstream", now)
	if err != nil || first.ExternalID != "upstream/segment" || first.Revision != 1 {
		t.Fatal(first, err)
	}
	content := first.Content
	content.Title = "An edited upstream segment"
	second, err := db.SaveCreatorDraftWithRequest(ctx, station.ID, first.ID, "alice", false, 1, content, "save-upstream", now.Add(time.Minute))
	if err != nil || second.Revision != 2 {
		t.Fatal(second, err)
	}
	createRetry, err := db.CreateCreatorDraftWithRequest(ctx, input, "alice", false, "upstream/segment", "create-upstream", now.Add(time.Hour))
	if err != nil || domain.JSONHash(createRetry) != domain.JSONHash(first) {
		t.Fatal("draft create receipt was replaced by latest work", createRetry, err)
	}
	saveRetry, err := db.SaveCreatorDraftWithRequest(ctx, station.ID, first.ID, "alice", false, 1, content, "save-upstream", now.Add(time.Hour))
	if err != nil || domain.JSONHash(saveRetry) != domain.JSONHash(second) {
		t.Fatal("draft save retry conflicted or moved original receipt", saveRetry, err)
	}
	if _, err := db.CreateCreatorDraftWithRequest(ctx, input, "alice", false, "upstream/segment", "another-create", now); !errors.Is(err, store.ErrDraftChanged) {
		t.Fatal("external draft identity duplicated", err)
	}
	content.Title = "Changed retry payload"
	if _, err := db.SaveCreatorDraftWithRequest(ctx, station.ID, first.ID, "alice", false, 1, content, "save-upstream", now); !errors.Is(err, store.ErrDraftOperationChanged) {
		t.Fatal("save request reuse accepted new draft work", err)
	}
}

func TestCreatorCopiedStorySnapshotsPreserveAuthorizedCrossOwnerEvidence(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source := creatorStationForOwner(t, db, "alice-reference-source", "alice")
	target := creatorStationForOwner(t, db, "bob-reference-copy", "bob")
	doc := createStoryDocument(t, db, source, "copyable-community-reference", "community")
	content := creatorContent()
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: doc.ID, Revision: 1}}
	content.Turns[0].SourceIDs = []string{doc.ID}
	sourceDraft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "source-reference-draft", StationID: source.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	sourceResult, err := db.PublishCreatorDraft(ctx, source.ID, sourceDraft.ID, "alice", "source-on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: source.SettingsVersion, RequestID: "source-reference-publication", ChangeKind: "style", Audience: "community"}, now)
	if err != nil {
		t.Fatal(err)
	}
	copy, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "cross-owner-snapshot-copy", StationID: target.ID, FromSegmentID: sourceResult.Segment.ID}, "bob", false, now.Add(time.Minute))
	if err != nil || len(copy.Content.StoryReferences) != 0 || len(copy.CopiedStoryReferences) != 1 || copy.CopiedReferenceAudience != "community" || copy.CopiedStoryReferences[0].Markdown != doc.Content.Markdown {
		t.Fatal("authorized copy lost frozen evidence or requested another owner's live library", copy, err)
	}
	changed := doc.Content
	changed.Audience, changed.Markdown = "private", "Later source-owner-only context"
	if _, err := db.SaveStoryDocument(ctx, "alice", doc.ID, "alice", false, store.StoryDocumentSaveRequest{Revision: 1, RequestID: "edit-copy-source", Content: changed}, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	result, err := db.PublishCreatorDraft(ctx, target.ID, copy.ID, "bob", "target-on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: target.SettingsVersion, RequestID: "publish-frozen-copy", ChangeKind: "style", Audience: "community"}, now.Add(3*time.Minute))
	if err != nil || len(result.Segment.StoryReferences) != 1 || domain.JSONHash(result.Segment.StoryReferences) != domain.JSONHash(sourceResult.Segment.StoryReferences) {
		t.Fatal("copied publication did not retain exact immutable reading evidence", result, err)
	}
	if _, err := db.StoryDocument(ctx, "alice", doc.ID, "bob", false); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("copy granted mutable source-library access", err)
	}
	// The original owner can deliberately replace copied evidence with another
	// exact owned revision. A default copy never follows the latest revision.
	otherStation := creatorStationForOwner(t, db, "alice-deliberate-reference-copy", "alice")
	ownedCopy, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "same-owner-copy", StationID: otherStation.ID, FromSegmentID: sourceResult.Segment.ID}, "alice", false, now.Add(4*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	ownedContent := ownedCopy.Content
	ownedContent.StoryReferences = []domain.StoryDocumentReference{{DocumentID: doc.ID, Revision: 2}}
	ownedCopy, err = db.SaveCreatorDraft(ctx, otherStation.ID, ownedCopy.ID, "alice", false, 1, ownedContent, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	ownedResult, err := db.PublishCreatorDraft(ctx, otherStation.ID, ownedCopy.ID, "alice", "owner-on-air", false, store.CreatorPublishRequest{Revision: 2, SettingsVersion: otherStation.SettingsVersion, RequestID: "replace-owned-copied-reference", ChangeKind: "style", Audience: "private"}, now.Add(6*time.Minute))
	if err != nil || len(ownedResult.Segment.StoryReferences) != 1 || ownedResult.Segment.StoryReferences[0].Revision != 2 || ownedResult.Segment.StoryReferences[0].Markdown != changed.Markdown {
		t.Fatal("explicit owned reference did not replace copied snapshot", ownedResult, err)
	}
}

func TestCreatorPrivateCopiedReferencesCannotWidenPublicationAudience(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	source := creatorStationForOwner(t, db, "private-copy-source", "alice")
	target := creatorStationForOwner(t, db, "private-copy-target", "alice")
	doc := createStoryDocument(t, db, source, "private-copy-reference", "private")
	content := creatorContent()
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: doc.ID, Revision: 1}}
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "private-copy-source-draft", StationID: source.ID, Content: content}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.PublishCreatorDraft(ctx, source.ID, draft.ID, "alice", "owner-on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: source.SettingsVersion, RequestID: "private-copy-source-publication", ChangeKind: "style", Audience: "private"}, now)
	if err != nil {
		t.Fatal(err)
	}
	copy, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "private-copy-target-draft", StationID: target.ID, FromSegmentID: first.Segment.ID}, "alice", false, now.Add(time.Minute))
	if err != nil || copy.CopiedReferenceAudience != "private" {
		t.Fatal(copy, err)
	}
	request := store.CreatorPublishRequest{Revision: 1, SettingsVersion: target.SettingsVersion, RequestID: "private-copy-cannot-widen", ChangeKind: "style", Audience: "community"}
	if _, err := db.PublishCreatorDraft(ctx, target.ID, copy.ID, "alice", "owner-on-air", false, request, now); !errors.Is(err, store.ErrCreatorInvalid) {
		t.Fatal("private copied evidence silently became community content", err)
	}
	request.RequestID, request.Audience = "private-copy-remains-private", "private"
	result, err := db.PublishCreatorDraft(ctx, target.ID, copy.ID, "alice", "owner-on-air", false, request, now)
	if err != nil || len(result.Publication.StoryReferences) != 1 || result.Publication.StoryReferences[0].Revision != 1 {
		t.Fatal("authorized private copy failed", result, err)
	}
}

func TestStoryDocumentSchemaMigrationPreservesExistingPublicationAndCompletionBytes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pre-reference-foundation.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	station := creatorStationFixture(t, db, "pre-reference-station")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "pre-reference-draft", StationID: station.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	result, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "on-air", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "pre-reference-publication", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := db.StationCoverage(ctx, station.ID, result.Segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompletePublication(ctx, "listener", "listener", false, exactRequest(mapping, "pre-reference-occurrence"), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw := scopeRawDatabase(t, path)
	if _, err := raw.Exec(`DROP TABLE creator_story_document_operations;
DROP TABLE creator_story_document_revisions;
DROP TABLE creator_story_documents;
DROP TABLE creator_draft_operations;
DROP INDEX creator_draft_external_identity;`); err != nil {
		t.Fatal(err)
	}
	before := scopeFixtureSnapshot(t, raw)
	var publicationRaw, completionRaw, draftRaw string
	if err := raw.QueryRow("SELECT data FROM station_publications WHERE id=?", result.Publication.ID).Scan(&publicationRaw); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow("SELECT data FROM listener_completion_facts LIMIT 1").Scan(&completionRaw); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow("SELECT data FROM creator_drafts WHERE id=?", draft.ID).Scan(&draftRaw); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw = scopeRawDatabase(t, path)
	if after := scopeFixtureSnapshot(t, raw); domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("reference migration rewrote existing reporting/publication/history rows")
	}
	for query, expected := range map[string]string{
		"SELECT data FROM station_publications LIMIT 1":      publicationRaw,
		"SELECT data FROM listener_completion_facts LIMIT 1": completionRaw,
		"SELECT data FROM creator_drafts LIMIT 1":            draftRaw,
	} {
		var actual string
		if err := raw.QueryRow(query).Scan(&actual); err != nil || actual != expected {
			t.Fatal("reference migration changed historical serialized bytes", query, err)
		}
	}
	var schemaVersion int
	if err := raw.QueryRow("PRAGMA schema_version").Scan(&schemaVersion); err != nil {
		t.Fatal(err)
	}
	rows, err := raw.Query("PRAGMA foreign_key_check")
	if err != nil || rows.Next() {
		t.Fatal("reference migration broke historical foreign keys", err)
	}
	rows.Close()
	raw.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw = scopeRawDatabase(t, path)
	var reopenedVersion int
	if err := raw.QueryRow("PRAGMA schema_version").Scan(&reopenedVersion); err != nil || reopenedVersion != schemaVersion {
		t.Fatal("ordinary reopen rebuilt reference schema", schemaVersion, reopenedVersion, err)
	}
}
