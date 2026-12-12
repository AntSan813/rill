package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func machineRequest(t *testing.T, f secureFixture, token, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	return secureRequest(t, f.handler, nil, method, path, body, status, map[string]string{"Authorization": "Bearer " + token, "Origin": ""})
}

func creatorMachineToken(t *testing.T, f secureFixture, station domain.Channel) (domain.CreatorToken, string) {
	t.Helper()
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/creator-tokens", domain.CreatorTokenRequest{Name: "Reviewed local factory"}, 201, nil)
	var value struct {
		Credential domain.CreatorToken `json:"credential"`
		Token      string              `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(value.Token, "ffcreator_") || value.Credential.StationID != station.ID || value.Credential.Revision != 1 {
		t.Fatal("invalid issued credential metadata")
	}
	return value.Credential, value.Token
}

func machineDocument(t *testing.T, f secureFixture, station domain.Channel, token, externalID, title, markdown, audience string) (domain.StoryDocument, store.StoryDocumentCreateRequest) {
	t.Helper()
	request := store.StoryDocumentCreateRequest{ExternalID: externalID, RequestID: "create-" + externalID, Content: domain.StoryDocumentContent{Title: title, Markdown: markdown, References: []domain.Reference{}, Categories: []string{"Technology"}, SourceIdentifier: "local-reviewed-export", Audience: audience}}
	w := machineRequest(t, f, token, "POST", "/v1/channels/"+station.ID+"/story-documents", request, 201)
	var value domain.StoryDocument
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value, request
}

func TestCreatorMachineDocumentDraftPublicationSnapshotsAndIndependentCompletion(t *testing.T) {
	f := invitedFixture(t)
	writer := &readingWriter{}
	speech := &segueSpeech{}
	f.server.Producer.Text, f.server.Audio.Speech = writer, speech
	station := originalStation(t, f, "community")
	_, token := creatorMachineToken(t, f, station)
	path := "/v1/channels/" + station.ID
	machineRequest(t, f, token, "GET", path, nil, 200)
	first, firstCreate := machineDocument(t, f, station, token, "feature-a", "A reviewed feature", "# Feature A\n\nOriginal Markdown explanation.", "community")
	second, _ := machineDocument(t, f, station, token, "feature-b", "A reviewed idea", "# Idea B\n\nIndependent reference context.", "community")
	firstRetry := machineRequest(t, f, token, "POST", path+"/story-documents", firstCreate, 201)
	var repeated domain.StoryDocument
	if err := json.Unmarshal(firstRetry.Body.Bytes(), &repeated); err != nil || repeated.ID != first.ID || repeated.Revision != 1 {
		t.Fatal("exact story creation retry duplicated or changed the document", err)
	}
	changedCreate := firstCreate
	changedCreate.Content.Markdown = "Changed operation payload"
	machineRequest(t, f, token, "POST", path+"/story-documents", changedCreate, 409)

	content := originalScript("A supplied weekly conversation")
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: first.ID, Revision: 1}, {DocumentID: second.ID, Revision: 1}}
	draftBody := map[string]any{"external_id": "weekly-segment", "request_id": "weekly-draft-create", "content": content}
	created := machineRequest(t, f, token, "POST", path+"/drafts", draftBody, 201)
	var draft domain.CreatorDraft
	if err := json.Unmarshal(created.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if retry := machineRequest(t, f, token, "POST", path+"/drafts", draftBody, 201); retry.Body.String() != created.Body.String() {
		t.Fatal("exact draft creation retry changed immutable receipt")
	}
	content.Context = "The supplied authoring context is preserved exactly."
	saveBody := map[string]any{"revision": draft.Revision, "request_id": "weekly-draft-save", "content": content}
	saved := machineRequest(t, f, token, "PATCH", path+"/drafts/"+draft.ID, saveBody, 200)
	if err := json.Unmarshal(saved.Body.Bytes(), &draft); err != nil || draft.Revision != 2 {
		t.Fatal("draft save failed", err)
	}
	if retry := machineRequest(t, f, token, "PATCH", path+"/drafts/"+draft.ID, saveBody, 200); retry.Body.String() != saved.Body.String() {
		t.Fatal("exact draft save retry advanced revision")
	}
	publishBody := store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: station.SettingsVersion, RequestID: "weekly-publication", ChangeKind: "style", Audience: "community"}
	published := machineRequest(t, f, token, "POST", path+"/drafts/"+draft.ID+"/publish", publishBody, 200)
	var result store.CreatorPublishResult
	if err := json.Unmarshal(published.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if retry := machineRequest(t, f, token, "POST", path+"/drafts/"+draft.ID+"/publish", publishBody, 200); retry.Body.String() != published.Body.String() {
		t.Fatal("publication retry changed immutable publication")
	}
	if len(result.Publication.StoryReferences) != 2 || len(result.Segment.StoryReferences) != 2 || result.Segment.Turns[0].Text != content.Turns[0].Text || result.Publication.Review != "creator-authored-unreviewed" {
		t.Fatal("finished script was not published verbatim with actual authorship and references")
	}
	updatedContent := first.Content
	updatedContent.Markdown, updatedContent.Audience = "# Feature A\n\nA later private revision.", "private"
	update := store.StoryDocumentSaveRequest{Revision: 1, RequestID: "feature-a-update", Content: updatedContent}
	updated := machineRequest(t, f, token, "PATCH", path+"/story-documents/"+first.ID, update, 200)
	if retry := machineRequest(t, f, token, "PATCH", path+"/story-documents/"+first.ID, update, 200); retry.Body.String() != updated.Body.String() {
		t.Fatal("story update retry changed revision")
	}
	machineRequest(t, f, token, "GET", path+"/story-documents/"+first.ID+"/revisions/1", nil, 200)
	old := machineRequest(t, f, token, "GET", path+"/publications/"+result.Publication.ID, nil, 200)
	if !strings.Contains(old.Body.String(), "Original Markdown explanation") || strings.Contains(old.Body.String(), "A later private revision") {
		t.Fatal("document edit changed the publication's exact reference snapshot")
	}
	for _, view := range []string{path + "/publications/" + result.Publication.ID, "/v1/segments/" + result.Segment.ID} {
		shared := secureRequest(t, f.handler, f.bobCookie, "GET", view, nil, 200, nil)
		for _, field := range []string{"origin_station_id", "external_id", "source_identifier", "local-reviewed-export"} {
			if strings.Contains(shared.Body.String(), field) {
				t.Fatal("published reference exposed private pipeline metadata", field)
			}
		}
		if !strings.Contains(shared.Body.String(), "Original Markdown explanation") || strings.Contains(shared.Body.String(), "A later private revision") {
			t.Fatal("a later private revision revoked or changed the intentionally shared historical reference")
		}
	}
	otherContent := originalScript("An independent treatment of feature A")
	otherContent.StoryReferences = []domain.StoryDocumentReference{{DocumentID: first.ID, Revision: 1}}
	otherCreated := machineRequest(t, f, token, "POST", path+"/drafts", map[string]any{"external_id": "independent-treatment", "request_id": "independent-create", "content": otherContent}, 201)
	var otherDraft domain.CreatorDraft
	if err := json.Unmarshal(otherCreated.Body.Bytes(), &otherDraft); err != nil {
		t.Fatal(err)
	}
	otherPublished := machineRequest(t, f, token, "POST", path+"/drafts/"+otherDraft.ID+"/publish", store.CreatorPublishRequest{Revision: otherDraft.Revision, SettingsVersion: station.SettingsVersion, RequestID: "independent-publish", ChangeKind: "style", Audience: "community"}, 200)
	var otherResult store.CreatorPublishResult
	if err := json.Unmarshal(otherPublished.Body.Bytes(), &otherResult); err != nil {
		t.Fatal(err)
	}
	for i, publication := range []domain.Publication{result.Publication, otherResult.Publication} {
		machineRequest(t, f, token, "PATCH", path+"/programming", domain.StationProgrammingRequest{RequestID: "enqueue-" + publication.ID, ExpectedRevision: i, Action: "enqueue", PublicationID: publication.ID}, 200)
	}
	coverage, err := f.server.Store.StationCoverage(context.Background(), station.ID, result.Segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	completion := map[string]any{"completion_id": "finished-weekly", "station_id": station.ID, "publication_id": result.Publication.ID, "segment_id": result.Segment.ID, "coverage": coverage.Coverage}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", completion, 200, nil)
	selection := readSelection(t, secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/listeners/"+f.alice.ListenerID+"/stations/"+station.ID+"/selection", nil, 200, nil).Body.Bytes())
	if selection.Selected == nil || selection.Selected.PublicationID != otherResult.Publication.ID {
		t.Fatal("completion of linked segment suppressed a separate treatment of the same document", selection)
	}
	documents := machineRequest(t, f, token, "GET", path+"/story-documents", nil, 200)
	var values []domain.StoryDocument
	if err := json.Unmarshal(documents.Body.Bytes(), &values); err != nil || len(values) != 2 {
		t.Fatal("client retries duplicated document records", err)
	}
	if writer.calls.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("creator upload/publication/programming/reference reads invoked providers")
	}
	ledger, err := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), station.ID)
	if err != nil || len(ledger) != 0 {
		t.Fatal("provider-free flow recorded paid attempts", err)
	}
}

func TestCreatorMachineStationScopesUnsupportedRoutesAndRevocation(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	other := originalStation(t, f, "community")
	credential, token := creatorMachineToken(t, f, station)
	_, otherToken := creatorMachineToken(t, f, other)
	path, otherPath := "/v1/channels/"+station.ID, "/v1/channels/"+other.ID
	document, _ := machineDocument(t, f, other, otherToken, "other-station-reference", "Private library context", "PRIVATE OTHER STATION CONTENT", "community")
	for _, route := range []string{otherPath, otherPath + "/drafts", otherPath + "/story-documents"} {
		machineRequest(t, f, token, "GET", route, nil, 403)
	}
	for _, route := range []string{path + "/story-documents/" + document.ID, path + "/story-documents/" + document.ID + "/revisions/1"} {
		machineRequest(t, f, token, "GET", route, nil, 403)
	}
	listed := machineRequest(t, f, token, "GET", path+"/story-documents", nil, 200)
	if strings.Contains(listed.Body.String(), document.ID) || strings.Contains(listed.Body.String(), "PRIVATE OTHER") {
		t.Fatal("token enumerated another station's owner library")
	}
	machineRequest(t, f, token, "PATCH", path+"/story-documents/"+document.ID, store.StoryDocumentSaveRequest{Revision: 1, RequestID: "foreign-edit", Content: document.Content}, 403)
	content := originalScript("Deliberate session reference across owned stations")
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: document.ID, Revision: 1}}
	body := map[string]any{"external_id": "foreign-doc-draft", "request_id": "foreign-doc-create", "content": content}
	machineRequest(t, f, token, "POST", path+"/drafts", body, 403)
	created := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts", body, 201, nil)
	var draft domain.CreatorDraft
	if err := json.Unmarshal(created.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{path + "/drafts", path + "/drafts/" + draft.ID} {
		blocked := machineRequest(t, f, token, "GET", route, nil, 403)
		if strings.Contains(blocked.Body.String(), document.ID) || strings.Contains(blocked.Body.String(), "PRIVATE OTHER") {
			t.Fatal("scope failure serialized foreign evidence")
		}
	}
	machineRequest(t, f, token, "POST", path+"/drafts", body, 403)
	machineRequest(t, f, token, "PATCH", path+"/drafts/"+draft.ID, map[string]any{"revision": 1, "request_id": "remove-foreign-ref", "content": originalScript("Remove reference")}, 403)
	publish := store.CreatorPublishRequest{Revision: 1, SettingsVersion: station.SettingsVersion, RequestID: "foreign-reference-publish", ChangeKind: "style", Audience: "community"}
	machineRequest(t, f, token, "POST", path+"/drafts/"+draft.ID+"/publish", publish, 403)
	published := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts/"+draft.ID+"/publish", publish, 200, nil)
	var result store.CreatorPublishResult
	if err := json.Unmarshal(published.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{path + "/publications", path + "/publications/" + result.Publication.ID} {
		machineRequest(t, f, token, "GET", route, nil, 403)
	}
	machineRequest(t, f, token, "POST", path+"/drafts/"+draft.ID+"/publish", publish, 403)
	machineRequest(t, f, token, "PATCH", path+"/programming", domain.StationProgrammingRequest{RequestID: "foreign-programming", ExpectedRevision: 0, Action: "enqueue", PublicationID: result.Publication.ID}, 403)
	copied := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts", map[string]any{"from_segment_id": result.Segment.ID}, 201, nil)
	var copyDraft domain.CreatorDraft
	if err := json.Unmarshal(copied.Body.Bytes(), &copyDraft); err != nil || len(copyDraft.CopiedStoryReferences) != 1 {
		t.Fatal("fixture did not pin copied reference evidence", err)
	}
	machineRequest(t, f, token, "GET", path+"/drafts/"+copyDraft.ID, nil, 403)
	for _, input := range []struct {
		method string
		path   string
		body   any
	}{
		{"GET", "/v1/channels", nil}, {"GET", "/v1/admin/accounts", nil}, {"GET", "/v1/auth/session", nil},
		{"POST", path + "/produce", map[string]any{}}, {"POST", "/v1/segments/" + result.Segment.ID + "/audio", map[string]any{}},
		{"POST", path + "/voice-auditions", map[string]any{}}, {"PATCH", path, map[string]any{}},
		{"POST", "/v1/listeners/" + f.alice.ListenerID + "/completed", map[string]any{}}, {"GET", path + "/creator-tokens", nil},
	} {
		secureRequest(t, f.handler, f.aliceCookie, input.method, input.path, input.body, 403, map[string]string{"Authorization": "Bearer " + token})
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/creator-tokens", nil, 404, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/creator-tokens", domain.CreatorTokenRequest{Name: "Not owned"}, 404, nil)
	originFailure := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creator-tokens", domain.CreatorTokenRequest{Name: "Wrong origin"}, 403, map[string]string{"Origin": "https://untrusted.example"})
	if originFailure.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("early creator credential origin failure became cacheable")
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", path+"?access_token="+token, nil, 400, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 401, map[string]string{"Authorization": "Bearer invalid"})
	metadata := secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/creator-tokens", nil, 200, nil)
	if strings.Contains(metadata.Body.String(), token) || strings.Contains(metadata.Body.String(), "token_hash") {
		t.Fatal("credential list exposed a secret/hash")
	}
	revokePath := path + "/creator-tokens/" + credential.ID + "/revoke"
	revoked := secureRequest(t, f.handler, f.aliceCookie, "POST", revokePath, map[string]int{"revision": 1}, 200, nil)
	if retry := secureRequest(t, f.handler, f.aliceCookie, "POST", revokePath, map[string]int{"revision": 1}, 200, nil); retry.Body.String() != revoked.Body.String() {
		t.Fatal("credential revocation retry was not stable")
	}
	machineRequest(t, f, token, "GET", path, nil, 401)
	f.server.Now = func() time.Time { return now.Add(30 * 24 * time.Hour) }
	machineRequest(t, f, otherToken, "GET", otherPath, nil, 401)
}

func TestCreatorMachineGrantExpiryAndSuspensionDoNotInheritAdminPrivilegesOrLogInputs(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	admin, err := f.server.Auth.CreateAccount(ctx, "machine-owner-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	adminCookie := loginCookie(t, f.server, f.handler, admin)
	f.alice, f.aliceCookie = planAccount(t, f, "machine-timed-owner", plans.Free)
	if _, err := f.server.Store.ChangeAccountGrant(ctx, admin.AccountID, f.alice.AccountID, "assign", 0, plans.Creator, time.Hour, "machine-test-grant", now); err != nil {
		t.Fatal(err)
	}
	station := originalStation(t, f, "private")
	_, token := creatorMachineToken(t, f, station)
	path := "/v1/channels/" + station.ID
	document, _ := machineDocument(t, f, station, token, "bounded-fixture", "Stored work", "REVIEWED MARKDOWN NEVER IN LOGS", "private")
	f.server.Now = func() time.Time { return now.Add(time.Hour) }
	f.server.Auth.Now = f.server.Now
	machineRequest(t, f, token, "GET", path+"/story-documents/"+document.ID, nil, 200)
	for _, input := range []struct {
		method, path string
		body         any
	}{
		{"POST", path + "/story-documents", map[string]any{}}, {"PATCH", path + "/story-documents/" + document.ID, map[string]any{}},
		{"POST", path + "/drafts", map[string]any{}}, {"POST", path + "/drafts/unused/publish", map[string]any{}},
		{"PATCH", path + "/programming", map[string]any{}},
	} {
		machineRequest(t, f, token, input.method, input.path, input.body, 403)
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/creator-tokens", nil, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/creator-tokens", domain.CreatorTokenRequest{Name: "No active grant"}, 403, nil)
	secureRequest(t, f.handler, adminCookie, "POST", path+"/creator-tokens", domain.CreatorTokenRequest{Name: "No arbitrary owner bypass"}, 404, nil)
	var logs bytes.Buffer
	f.server.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	machineRequest(t, f, token, "GET", path+"/story-documents/"+document.ID, nil, 200)
	machineRequest(t, f, token, "POST", path+"/drafts", map[string]any{"content": "REVIEWED MARKDOWN NEVER IN LOGS"}, 403)
	queryFailure := secureRequest(t, f.handler, f.aliceCookie, "GET", path+"?token="+token, nil, 400, nil)
	if queryFailure.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("early query credential failure became cacheable")
	}
	if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), document.ID) || strings.Contains(logs.String(), "REVIEWED MARKDOWN") {
		t.Fatal("credential, request locator or supplied content reached diagnostic logs")
	}
	if err := f.server.Store.RevokeAccount(ctx, f.alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	machineRequest(t, f, token, "GET", path+"/story-documents/"+document.ID, nil, 401)
}
