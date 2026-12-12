package api

import (
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerDeveloperRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/settings/developer", s.developerSettings)
	mux.HandleFunc("PATCH /v1/admin/settings/developer", s.updateDeveloperSettings)
	mux.HandleFunc("GET /v1/admin/settings/developer/revisions", s.developerSettingsRevisions)
}

func developerAdmin(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	if !localAdmin(r) {
		apiError(w, http.StatusForbidden, "admin_required", "Only an administrator can change developer settings.")
		return false
	}
	return true
}

func (s *Server) developerSettings(w http.ResponseWriter, r *http.Request) {
	if !developerAdmin(w, r) {
		return
	}
	value, err := s.Store.DeveloperSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) updateDeveloperSettings(w http.ResponseWriter, r *http.Request) {
	if !developerAdmin(w, r) {
		return
	}
	var patch domain.DeveloperSettingsPatch
	if !decode(w, r, &patch) {
		return
	}
	actor := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		actor = principal.AccountID
	}
	value, err := s.Store.SaveDeveloperSettings(r.Context(), patch, actor, s.Auth == nil && localAdmin(r), s.now())
	switch {
	case errors.Is(err, store.ErrConflict):
		apiError(w, http.StatusConflict, "settings_changed", "Developer settings changed in another window. Reload before saving.")
	case errors.Is(err, auth.ErrInvalidInput):
		apiError(w, http.StatusBadRequest, "invalid_developer_settings", "Choose valid preparation settings, a story length and a 30–600-second catalog refresh limit.")
	case errors.Is(err, auth.ErrUnauthorized), errors.Is(err, auth.ErrAccountNotFound):
		apiError(w, http.StatusForbidden, "admin_required", "An active administrator account is required.")
	case err != nil:
		s.fail(w, err)
	default:
		if value.PrepareStories != "ahead_of_time" {
			s.cancelDeveloperPreparation()
		}
		s.wakeDeveloperPreparation()
		writeJSON(w, http.StatusOK, value)
	}
}

func (s *Server) developerSettingsRevisions(w http.ResponseWriter, r *http.Request) {
	if !developerAdmin(w, r) {
		return
	}
	values, err := s.Store.DeveloperSettingsRevisions(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": values})
}
