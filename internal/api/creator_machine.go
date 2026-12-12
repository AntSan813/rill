package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) registerCreatorMachineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/channels/{id}/creator-tokens", s.creatorTokens)
	mux.HandleFunc("POST /v1/channels/{id}/creator-tokens", s.issueCreatorToken)
	mux.HandleFunc("POST /v1/channels/{id}/creator-tokens/{token}/revoke", s.revokeCreatorToken)
	s.registerStoryDocumentRoutes(mux)
	s.registerStationProgrammingRoutes(mux)
}

// creatorMachineRoute is a finite method/path allowlist. A credential never
// turns into a browser session or authorizes arbitrary generation, listener history,
// station settings, source ingestion, arbitrary account resources or admins.
func creatorMachineRoute(r *http.Request) (string, plans.Capability, bool) {
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 4 || parts[0] != "" || parts[1] != "v1" || parts[2] != "channels" || parts[3] == "" {
		return "", "", false
	}
	station := parts[3]
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if len(parts) == 4 && read {
		return station, "", true
	}
	if len(parts) < 5 {
		return "", "", false
	}
	switch parts[4] {
	case "draft-generations":
		if read && (len(parts) == 5 || len(parts) == 6 && parts[5] != "") {
			return station, "", true
		}
		if len(parts) == 5 && r.Method == http.MethodPost {
			return station, plans.NewProduction, true
		}
	case "story-documents":
		if read && (len(parts) == 5 || len(parts) == 6 && parts[5] != "" || len(parts) == 8 && parts[5] != "" && parts[6] == "revisions" && parts[7] != "") {
			return station, "", true
		}
		if len(parts) == 5 && r.Method == http.MethodPost || len(parts) == 6 && parts[5] != "" && r.Method == http.MethodPatch {
			return station, plans.WriteScripts, true
		}
	case "drafts":
		if read && (len(parts) == 5 || len(parts) == 6 && parts[5] != "") {
			return station, "", true
		}
		if len(parts) == 5 && r.Method == http.MethodPost || len(parts) == 6 && parts[5] != "" && r.Method == http.MethodPatch {
			return station, plans.WriteScripts, true
		}
		if len(parts) == 7 && parts[5] != "" && parts[6] == "publish" && r.Method == http.MethodPost {
			return station, plans.PublishScripts, true
		}
	case "publications":
		if read && (len(parts) == 5 || len(parts) == 6 && parts[5] != "") {
			return station, "", true
		}
	case "programming":
		if len(parts) == 5 && read {
			return station, "", true
		}
		if len(parts) == 5 && r.Method == http.MethodPatch {
			return station, plans.PublishScripts, true
		}
	}
	return "", "", false
}

func queryCredential(r *http.Request) bool {
	for key := range r.URL.Query() {
		normalized := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
		switch normalized {
		case "token", "accesstoken", "creatortoken", "authorization", "bearer", "credential", "apikey":
			return true
		}
	}
	return false
}

func (s *Server) creatorMachineFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrCreatorCredential), errors.Is(err, auth.ErrUnauthorized):
		apiError(w, http.StatusUnauthorized, "creator_credential_required", "Use an active creator credential for this station.")
	case errors.Is(err, store.ErrCreatorCredentialScope):
		apiError(w, http.StatusForbidden, "creator_credential_scope", "This credential permits only its station's creator documents, drafts, publications and programming.")
	case errors.Is(err, store.ErrCreatorGenerationPermission):
		apiError(w, http.StatusForbidden, "generation_permission_required", "Use a newly issued creator credential with explicit generation permission.")
	case errors.Is(err, store.ErrCreatorTokenLimit):
		apiError(w, http.StatusConflict, "creator_token_limit", "Revoke an existing credential before issuing more than five active credentials for this station.")
	case errors.Is(err, store.ErrCreatorTokenChanged):
		apiError(w, http.StatusConflict, "creator_token_changed", "Reload the credential's current revision before revoking it.")
	case errors.Is(err, store.ErrCreatorTokenInvalid):
		apiError(w, http.StatusUnprocessableEntity, "invalid_creator_token", "Give the credential a name within 80 characters and a lifetime of 1–90 days.")
	default:
		if blocked, ok := usage.Blocked(err); ok && blocked.Code == "plan_required" {
			planRequired(w, plans.WriteScripts)
			return
		}
		s.fail(w, err)
	}
}

// creatorBearerAccess runs before session resolution. Authorization headers on
// unsupported routes are rejected even when a valid browser cookie is present.
func (s *Server) creatorBearerAccess(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	station, capability, allowed := creatorMachineRoute(r)
	if !allowed {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ffagent_") {
			s.agentFailure(w, store.ErrAgentCredential)
			return r, false
		}
		s.creatorMachineFailure(w, store.ErrCreatorCredentialScope)
		return r, false
	}
	if s.Auth == nil || auth.ValidateOrigin(s.Auth.Origin) != nil {
		s.creatorMachineFailure(w, store.ErrCreatorCredential)
		return r, false
	}
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		s.creatorMachineFailure(w, store.ErrCreatorCredential)
		return r, false
	}
	parts := strings.Fields(headers[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		s.creatorMachineFailure(w, store.ErrCreatorCredential)
		return r, false
	}
	principal, scope, err := s.Store.AuthorizeCreatorToken(r.Context(), station, parts[1], capability, s.now())
	if err != nil {
		if denied, ok := usage.Blocked(err); ok && denied.Code == "plan_required" {
			planRequired(w, capability)
			return r, false
		}
		s.creatorMachineFailure(w, err)
		return r, false
	}
	ctx := auth.WithCreatorCredential(auth.WithPrincipal(r.Context(), principal), scope)
	r = r.WithContext(ctx)
	return r, true
}

func snapshotDocumentReferences(values []domain.StoryDocumentSnapshot) []domain.StoryDocumentReference {
	refs := make([]domain.StoryDocumentReference, 0, len(values))
	for _, value := range values {
		refs = append(refs, domain.StoryDocumentReference{DocumentID: value.ID, Revision: value.Revision})
	}
	return refs
}

func (s *Server) creatorReferenceScope(w http.ResponseWriter, r *http.Request, station string, refs []domain.StoryDocumentReference) bool {
	if err := s.Store.ValidateCreatorReferenceScope(r.Context(), station, refs); err != nil {
		s.creatorMachineFailure(w, err)
		return false
	}
	return true
}

func (s *Server) creatorDraftReferenceScope(w http.ResponseWriter, r *http.Request, value domain.CreatorDraft) bool {
	refs := append([]domain.StoryDocumentReference{}, value.Content.StoryReferences...)
	refs = append(refs, snapshotDocumentReferences(value.CopiedStoryReferences)...)
	return s.creatorReferenceScope(w, r, value.StationID, refs)
}

func (s *Server) creatorResultReferenceScope(w http.ResponseWriter, r *http.Request, value store.CreatorPublishResult) bool {
	return s.creatorReferenceScope(w, r, value.Publication.StationID, snapshotDocumentReferences(value.Publication.StoryReferences)) &&
		s.creatorReferenceScope(w, r, value.Publication.StationID, snapshotDocumentReferences(value.Segment.StoryReferences))
}

func (s *Server) creatorSessionAccount(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.Auth == nil {
		apiError(w, http.StatusNotFound, "not_found", "Creator credentials require invited-account access.")
		return "", false
	}
	if _, machine := auth.CreatorCredentialFromContext(r.Context()); machine || len(r.Header.Values("Authorization")) != 0 {
		s.creatorMachineFailure(w, store.ErrCreatorCredentialScope)
		return "", false
	}
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		apiError(w, http.StatusUnauthorized, "authentication_required", "Sign in with the station owner's invited account.")
		return "", false
	}
	return principal.AccountID, true
}

func (s *Server) creatorTokens(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	accountID, ok := s.creatorSessionAccount(w, r)
	if !ok {
		return
	}
	values, err := s.Store.CreatorTokens(r.Context(), r.PathValue("id"), accountID, s.now())
	if err != nil {
		s.creatorMachineFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, values)
}

func (s *Server) issueCreatorToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	accountID, ok := s.creatorSessionAccount(w, r)
	if !ok {
		return
	}
	var request domain.CreatorTokenRequest
	if !decode(w, r, &request) {
		return
	}
	value, token, err := s.Store.IssueCreatorToken(r.Context(), r.PathValue("id"), accountID, request, s.now())
	if err != nil {
		s.creatorMachineFailure(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"credential": value, "token": token})
}

func (s *Server) revokeCreatorToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	accountID, ok := s.creatorSessionAccount(w, r)
	if !ok {
		return
	}
	var request struct {
		Revision int `json:"revision"`
	}
	if !decode(w, r, &request) {
		return
	}
	value, err := s.Store.RevokeCreatorToken(r.Context(), r.PathValue("id"), r.PathValue("token"), accountID, request.Revision, s.now())
	if err != nil {
		s.creatorMachineFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
