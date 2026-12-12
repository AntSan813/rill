package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerAdvertisingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /ads.txt", s.adsTXT)
	mux.HandleFunc("GET /v1/admin/settings/advertising", s.advertisingSettings)
	mux.HandleFunc("PUT /v1/admin/settings/advertising", s.updateAdvertisingSettings)
	mux.HandleFunc("GET /v1/admin/settings/advertising/revisions", s.advertisingRevisions)
	mux.HandleFunc("GET /v1/listeners/{id}/ad-policy", s.listenerAdPolicy)
	s.registerSponsorSpotRoutes(mux)
}

// adsTXT supports publisher verification before either placement is enabled.
// The publisher identifier is public; no other configuration is exposed.
func (s *Server) adsTXT(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	settings, err := s.Store.AdvertisingSettings(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	if err != nil || settings.Google == nil || settings.Google.DisplayClient == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method != http.MethodHead {
		w.Write([]byte("google.com, " + strings.TrimPrefix(settings.Google.DisplayClient, "ca-") + ", DIRECT, f08c47fec0942fa0\n"))
	}
}

func (s *Server) advertisingAdmin(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	if !localAdmin(r) {
		apiError(w, http.StatusForbidden, "admin_required", "Only an administrator can configure advertising.")
		return false
	}
	return true
}

func (s *Server) advertisingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, advertising.ErrInvalidPolicy), errors.Is(err, auth.ErrInvalidInput):
		apiError(w, http.StatusBadRequest, "invalid_advertising", "Choose a recurrence basis and positive Free/Creator intervals, with Creator's interval longer than Free's. Studio stays ad-free. Google placements require valid Google audio/display identifiers.")
	case errors.Is(err, store.ErrConflict):
		apiError(w, http.StatusConflict, "advertising_changed", "Advertising settings changed in another window. Reload before saving.")
	case errors.Is(err, auth.ErrUnauthorized), errors.Is(err, auth.ErrAccountNotFound):
		apiError(w, http.StatusUnauthorized, "authentication_required", "Sign in with an active account.")
	default:
		s.fail(w, err)
	}
}

func writeAdvertisingSettings(w http.ResponseWriter, value advertising.Settings) {
	writeJSON(w, http.StatusOK, struct {
		Settings  advertising.Settings `json:"settings"`
		Creatives []any                `json:"creatives"`
	}{value, []any{}})
}

func (s *Server) advertisingSettings(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	value, err := s.Store.AdvertisingSettings(r.Context())
	if err != nil {
		s.advertisingError(w, err)
		return
	}
	writeAdvertisingSettings(w, value)
}

func (s *Server) updateAdvertisingSettings(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	var body struct {
		Revision int64 `json:"revision"`
		advertising.Policy
	}
	if !decode(w, r, &body) {
		return
	}
	actor := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		actor = principal.AccountID
	}
	value, err := s.Store.SaveAdvertisingSettings(r.Context(), body.Policy, body.Revision, actor, s.Auth == nil && localAdmin(r), s.now())
	if err != nil {
		s.advertisingError(w, err)
		return
	}
	writeAdvertisingSettings(w, value)
}

func (s *Server) advertisingRevisions(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	value, err := s.Store.AdvertisingRevisions(r.Context())
	if err != nil {
		s.advertisingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) listenerAdPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !matchingListener(w, r) {
		return
	}
	var value advertising.ListenerPolicy
	var err error
	if s.Auth != nil {
		principal, ok := auth.FromContext(r.Context())
		if !ok {
			apiError(w, http.StatusUnauthorized, "authentication_required", "Sign in with an invited account.")
			return
		}
		value, err = s.Store.ListenerAdvertisingPolicy(r.Context(), principal.AccountID, s.now())
	} else {
		var settings advertising.Settings
		settings, err = s.Store.AdvertisingSettings(r.Context())
		value = advertising.LocalPolicy(settings)
	}
	if err != nil {
		s.advertisingError(w, err)
		return
	}
	if !s.attachSponsorSpots(w, r, &value) {
		return
	}
	writeJSON(w, http.StatusOK, value)
}
