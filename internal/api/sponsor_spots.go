package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) registerSponsorSpotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/sponsor-spots", s.adminSponsorSpots)
	mux.HandleFunc("POST /v1/admin/sponsor-spots", s.createSponsorSpot)
	mux.HandleFunc("PUT /v1/admin/sponsor-spots/{id}", s.updateSponsorSpot)
	mux.HandleFunc("POST /v1/admin/sponsor-spots/{id}/recording", s.recordSponsorSpot)
	mux.HandleFunc("GET /v1/sponsor-spots/{id}/audio", s.sponsorSpotAudio)
	mux.HandleFunc("POST /v1/listeners/{id}/sponsor-plays", s.listenerSponsorPlay)
	mux.HandleFunc("POST /v1/public/sponsor-plays", s.publicSponsorPlay)
}

func (s *Server) sponsorSpotError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, advertising.ErrInvalidSponsorSpot):
		message := strings.TrimPrefix(err.Error(), advertising.ErrInvalidSponsorSpot.Error()+": ")
		apiError(w, http.StatusBadRequest, "invalid_sponsor_spot", message)
	case errors.Is(err, store.ErrConflict):
		apiError(w, http.StatusConflict, "advertising_changed", "This sponsor spot changed in another window. Reload before saving.")
	default:
		s.fail(w, err)
	}
}

// Keep recording eligibility authoritative on the server, including for local
// administrators whose plain-HTTP browsers do not expose WebCrypto.
func sponsorSpotResponse(value advertising.SponsorSpot) any {
	return struct {
		advertising.SponsorSpot
		RecordingCurrent bool `json:"recording_current"`
	}{value, value.CurrentRecording()}
}

func (s *Server) adminSponsorSpots(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	spots, err := s.Store.SponsorSpots(r.Context(), s.now())
	if err != nil {
		s.sponsorSpotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Spots  []store.SponsorSpotWithReport `json:"spots"`
		Limits advertising.SponsorLimits     `json:"limits"`
	}{spots, advertising.SponsorSpotLimits()})
}

type sponsorSpotRequest struct {
	Sponsor  string     `json:"sponsor"`
	Script   string     `json:"script"`
	Voice    string     `json:"voice"`
	StartsAt time.Time  `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at"`
	DailyCap *int       `json:"daily_cap"`
	Enabled  bool       `json:"enabled"`
}

func (body sponsorSpotRequest) spot() advertising.SponsorSpot {
	cap := advertising.SponsorSpotLimits().DefaultDailyCap
	if body.DailyCap != nil {
		cap = *body.DailyCap
	}
	return advertising.SponsorSpot{Sponsor: body.Sponsor, Script: body.Script, Voice: body.Voice, StartsAt: body.StartsAt, EndsAt: body.EndsAt, DailyCap: cap, Enabled: body.Enabled}
}

func (s *Server) validSponsorInput(w http.ResponseWriter, r *http.Request, body sponsorSpotRequest, savedVoice string) bool {
	if body.DailyCap != nil && *body.DailyCap == 0 {
		apiError(w, http.StatusBadRequest, "invalid_sponsor_spot", "Choose a daily limit of at least 1.")
		return false
	}
	voice := strings.TrimSpace(body.Voice)
	if savedVoice != "" && voice == savedVoice {
		return true
	}
	for _, available := range providers.Voices(s.Audio.SpeechProvider(s.pinModels(r.Context()))) {
		if available.ID == voice {
			return true
		}
	}
	apiError(w, http.StatusBadRequest, "invalid_sponsor_spot", "Choose a voice available from the configured speech provider.")
	return false
}

func (s *Server) createSponsorSpot(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	var body sponsorSpotRequest
	if !decode(w, r, &body) || !s.validSponsorInput(w, r, body, "") {
		return
	}
	if body.Enabled {
		apiError(w, http.StatusBadRequest, "invalid_sponsor_spot", "Create the spot turned off, then record its script before turning it on.")
		return
	}
	value, err := s.Store.CreateSponsorSpot(r.Context(), body.spot(), s.now())
	if err != nil {
		s.sponsorSpotError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sponsorSpotResponse(value))
}

func (s *Server) updateSponsorSpot(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	var body struct {
		sponsorSpotRequest
		Revision int64 `json:"revision"`
	}
	if !decode(w, r, &body) {
		return
	}
	saved, err := s.Store.SponsorSpot(r.Context(), r.PathValue("id"))
	if err != nil {
		s.sponsorSpotError(w, err)
		return
	}
	if !s.validSponsorInput(w, r, body.sponsorSpotRequest, saved.Voice) {
		return
	}
	value := body.spot()
	value.ID = r.PathValue("id")
	value, err = s.Store.SaveSponsorSpot(r.Context(), value, body.Revision, s.now())
	if err != nil {
		s.sponsorSpotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sponsorSpotResponse(value))
}

func (s *Server) recordSponsorSpot(w http.ResponseWriter, r *http.Request) {
	if !s.advertisingAdmin(w, r) {
		return
	}
	var body struct {
		Revision int64 `json:"revision"`
	}
	if !decode(w, r, &body) {
		return
	}
	value, err := s.Store.SponsorSpot(r.Context(), r.PathValue("id"))
	if err != nil {
		s.sponsorSpotError(w, err)
		return
	}
	if body.Revision < 1 || value.Revision != body.Revision {
		s.sponsorSpotError(w, store.ErrConflict)
		return
	}
	if !s.validSponsorInput(w, r, sponsorSpotRequest{Voice: value.Voice}, "") {
		return
	}
	r = r.WithContext(s.pinModels(r.Context()))
	segment := domain.Segment{ID: value.ID, Turns: []domain.Turn{{HostID: "sponsor-reader", Kind: "commentary", Text: value.Script}}}
	hosts := []domain.Host{{ID: "sponsor-reader", Name: "Sponsor read", Voice: value.Voice, Delivery: "A clear, warm announcer reading a short sponsor message at an easy pace."}}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	asset, err := s.Audio.RenderSegment(usage.WithScope(ctx, "", value.ID, "sponsor_spot"), segment, hosts)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !advertising.ValidSponsorDuration(asset.DurationSeconds) {
		apiError(w, http.StatusUnprocessableEntity, "sponsor_spot_too_long", advertising.SponsorDurationMessage(asset.DurationSeconds))
		return
	}
	// A long provider request must not outlive revoked administrator access.
	if s.Auth != nil && !auth.IsOperator(r.Context()) {
		session, err := s.Auth.Resolve(r)
		if err != nil {
			s.advertisingError(w, err)
			return
		}
		if !session.Principal.IsAdmin() {
			apiError(w, http.StatusForbidden, "admin_required", "Only an administrator can configure advertising.")
			return
		}
	}
	value, err = s.Store.SaveSponsorRecording(r.Context(), value.ID, body.Revision, advertising.SponsorRecording{AudioKey: asset.Key, DurationSeconds: asset.DurationSeconds, Fingerprint: value.Fingerprint(), RecordedAt: s.now()}, s.now())
	if err != nil {
		s.sponsorSpotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sponsorSpotResponse(value))
}

func (s *Server) sponsorSpotAudio(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	admin := auth.IsOperator(r.Context()) || s.Auth == nil && localAdmin(r)
	if s.Auth != nil && !admin {
		if session, err := s.Auth.Resolve(r); err == nil {
			admin = session.Principal.IsAdmin()
		}
	}
	allowed, err := s.Store.SponsorAudioAllowed(r.Context(), r.PathValue("id"), key, admin, s.now())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	if !allowed {
		apiError(w, http.StatusNotFound, "not_found", "This sponsor recording is unavailable.")
		return
	}
	asset, err := s.Audio.CachedAsset(key)
	if err != nil {
		apiError(w, http.StatusNotFound, "not_found", "This sponsor recording is unavailable.")
		return
	}
	w.Header().Set("Content-Location", recordingURL(r.URL.Path, asset))
	serveAudio(w, r, asset, publicRecordingCache)
}

func (s *Server) attachSponsorSpots(w http.ResponseWriter, r *http.Request, value *advertising.ListenerPolicy) bool {
	value.SponsorSpots = []advertising.SponsorSpotPolicy{}
	if !value.Enabled || value.AdFree || value.EffectiveTier == nil {
		return true
	}
	spots, err := s.Store.ActiveSponsorSpots(r.Context(), s.now())
	if err != nil {
		s.sponsorSpotError(w, err)
		return false
	}
	for _, spot := range spots {
		value.SponsorSpots = append(value.SponsorSpots, advertising.SponsorSpotPolicy{ID: spot.ID, Sponsor: spot.Sponsor, AudioURL: "/v1/sponsor-spots/" + url.PathEscape(spot.ID) + "/audio?key=" + url.QueryEscape(spot.Recording.AudioKey), DurationSeconds: spot.Recording.DurationSeconds, DailyCap: spot.DailyCap})
	}
	return true
}

func (s *Server) listenerSponsorPlay(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	var body store.SponsorPlay
	if !decode(w, r, &body) {
		return
	}
	account := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		account = principal.AccountID
	}
	s.saveSponsorPlay(w, r, r.PathValue("id"), body, false, account)
}

func (s *Server) publicSponsorPlay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		store.SponsorPlay
		DeviceID string `json:"device_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !validTelemetryDevice(body.DeviceID) {
		apiError(w, http.StatusBadRequest, "invalid_device", "Send a random device ID of up to 64 letters, numbers, underscores or hyphens.")
		return
	}
	if err := body.SponsorPlay.Validate(); err != nil {
		s.sponsorPlayError(w, err)
		return
	}
	now := s.now()
	if s.takePublicTelemetry(now, r, 1) == 0 || s.telemetryLimits.Take(now, "public-sponsor-plays:device:"+body.DeviceID, time.Minute, insights.TelemetryLimitKeysMax, insights.PublicPlaysPerMinute, 1) == 0 {
		w.Header().Set("Retry-After", "60")
		apiError(w, http.StatusTooManyRequests, "rate_limited", "Too many play receipts. Try again shortly.")
		return
	}
	s.saveSponsorPlay(w, r, store.GuestListenerID(body.DeviceID), body.SponsorPlay, true, "")
}

func (s *Server) sponsorPlayError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrPlayChanged):
		apiError(w, http.StatusConflict, "play_changed", "This play ID already identifies a different playback occurrence.")
	case errors.Is(err, store.ErrInvalidPlay):
		apiError(w, http.StatusBadRequest, "invalid_play", "Send a valid sponsor play identity and a nonnegative heard time.")
	default:
		s.fail(w, err)
	}
}

func (s *Server) saveSponsorPlay(w http.ResponseWriter, r *http.Request, listener string, body store.SponsorPlay, guest bool, account string) {
	if err := s.Store.RecordSponsorPlay(r.Context(), listener, body, guest, account, s.now()); err != nil {
		s.sponsorPlayError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}
