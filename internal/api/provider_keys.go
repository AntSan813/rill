package api

import (
	"context"
	"net/http"

	"github.com/AntSan813/rill/internal/providers"
)

type providerKeyStatus struct {
	providers.ProviderStatus
	Revision int64 `json:"revision"`
}

func (s *Server) providerKeyStatuses(ctx context.Context) ([]providerKeyStatus, error) {
	revisions, err := s.providerEntryRevisions(ctx)
	if err != nil {
		return nil, err
	}
	values := []providerKeyStatus{}
	for _, status := range s.Models.ProviderStatuses() {
		values = append(values, providerKeyStatus{ProviderStatus: status, Revision: revisions[status.Provider]})
	}
	return values, nil
}

func (s *Server) refreshModelCatalog(w http.ResponseWriter, r *http.Request) {
	if !s.modelSettingsAdmin(w, r) {
		return
	}
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.Models.RefreshCatalog(r.Context(), true)
	s.writeModelSettings(w, r)
}

func (s *Server) writeModelSettings(w http.ResponseWriter, r *http.Request) {
	settings, _, err := s.Store.ModelSettings(r.Context())
	if err != nil {
		s.modelSettingsError(w, err)
		return
	}
	value, err := s.modelSettingsValue(r.Context(), settings)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) saveProviderEntry(w http.ResponseWriter, r *http.Request) {
	s.updateProviderEntry(w, r, false)
}

func (s *Server) removeProviderEntry(w http.ResponseWriter, r *http.Request) {
	s.updateProviderEntry(w, r, true)
}

func (s *Server) updateProviderEntry(w http.ResponseWriter, r *http.Request, remove bool) {
	if !s.modelSettingsAdmin(w, r) {
		return
	}
	var body providerEdit
	if !decode(w, r, &body) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.editProviderEntryLocked(w, r, body, remove)
}
