package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/store"
)

func validTelemetryDevice(device string) bool {
	return len(device) <= insights.PlayIDMax && listenerID.MatchString(device)
}

func (s *Server) listenerPlay(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	var body store.Play
	if !decode(w, r, &body) || !s.validatePlay(w, body) {
		return
	}
	if !s.listenerStation(w, r, body.StationID) {
		return
	}
	// Use the bound path identity even for trusted-local calls without a header.
	// It must not inherit a different prototype actor for publication access.
	allowed, err := s.canReadStationSegment(r.Context(), body.StationID, body.SegmentID, r.PathValue("id"), localAdmin(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !allowed {
		apiError(w, http.StatusNotFound, "not_found", "This publication is unavailable to your account.")
		return
	}
	if !s.playPublication(w, r, body) {
		return
	}
	account := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		account = principal.AccountID
	}
	s.savePlay(w, r, r.PathValue("id"), body, false, account)
}

func (s *Server) validatePlay(w http.ResponseWriter, body store.Play) bool {
	if err := body.Validate(); err != nil {
		apiError(w, http.StatusBadRequest, "invalid_play", "Send a valid play identity, context and bounded measurements.")
		return false
	}
	return true
}

func (s *Server) playPublication(w http.ResponseWriter, r *http.Request, body store.Play) bool {
	if body.PublicationID == "" {
		return true
	}
	value, err := s.Store.StationCoverage(r.Context(), body.StationID, body.SegmentID)
	if err != nil {
		s.fail(w, err)
		return false
	}
	if value.PublicationID != body.PublicationID {
		apiError(w, http.StatusNotFound, "not_found", "The requested publication does not exist.")
		return false
	}
	return true
}

func (s *Server) savePlay(w http.ResponseWriter, r *http.Request, listener string, body store.Play, guest bool, account string) {
	err := s.Store.RecordPlay(r.Context(), listener, body, guest, account, s.now())
	switch {
	case errors.Is(err, store.ErrPlayChanged):
		apiError(w, http.StatusConflict, "play_changed", "This play ID already identifies a different playback occurrence.")
	case errors.Is(err, store.ErrInvalidPlay):
		apiError(w, http.StatusBadRequest, "invalid_play", "Send a valid play identity, context and bounded measurements.")
	case err != nil:
		s.fail(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
	}
}

func (s *Server) publicPlay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		store.Play
		DeviceID string `json:"device_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !validTelemetryDevice(body.DeviceID) {
		apiError(w, http.StatusBadRequest, "invalid_device", "Send a random device ID of up to 64 letters, numbers, underscores or hyphens.")
		return
	}
	if !s.validatePlay(w, body.Play) {
		return
	}
	now := s.now()
	// The peer pays before its chosen device ID is checked, matching account
	// attempt admission and preventing device rotation from bypassing the limit.
	if s.takePublicTelemetry(now, r, 1) == 0 || s.telemetryLimits.Take(now, "public-plays:device:"+body.DeviceID, time.Minute, insights.TelemetryLimitKeysMax, insights.PublicPlaysPerMinute, 1) == 0 {
		w.Header().Set("Retry-After", "60")
		apiError(w, http.StatusTooManyRequests, "rate_limited", "Too many play receipts. Try again shortly.")
		return
	}
	// Reuse anonymous playback's complete current station/publication/recording
	// checks. A public station alone cannot authorize an unpublished segment.
	if _, _, _, err := s.publicRecording(r.Context(), body.StationID, body.SegmentID, ""); err != nil {
		s.fail(w, err)
		return
	}
	if !s.playPublication(w, r, body.Play) {
		return
	}
	s.savePlay(w, r, store.GuestListenerID(body.DeviceID), body.Play, true, "")
}

type clientErrorRequest struct {
	Errors []store.ClientError `json:"errors"`
}

func (s *Server) listenerClientErrors(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	var body clientErrorRequest
	if !decode(w, r, &body) || !s.validateClientErrors(w, body.Errors) {
		return
	}
	for _, item := range body.Errors {
		if item.StationID != "" && !s.listenerStation(w, r, item.StationID) {
			return
		}
	}
	s.saveClientErrors(w, r, r.PathValue("id"), body.Errors, len(body.Errors))
}

func (s *Server) publicClientErrors(w http.ResponseWriter, r *http.Request) {
	var body struct {
		clientErrorRequest
		DeviceID string `json:"device_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !validTelemetryDevice(body.DeviceID) {
		apiError(w, http.StatusBadRequest, "invalid_device", "Send a random device ID of up to 64 letters, numbers, underscores or hyphens.")
		return
	}
	if !s.validateClientErrors(w, body.Errors) {
		return
	}
	accepted := s.takePublicTelemetry(s.now(), r, len(body.Errors))
	for _, item := range body.Errors {
		if item.StationID != "" {
			if _, err := s.publicChannel(r.Context(), item.StationID); err != nil {
				s.fail(w, err)
				return
			}
		}
	}
	s.saveClientErrors(w, r, store.GuestListenerID(body.DeviceID), body.Errors, accepted)
}

func (s *Server) takePublicTelemetry(now time.Time, r *http.Request, n int) int {
	return s.telemetryLimits.Take(now, "public-telemetry:peer:"+accountPeer(r), time.Minute, insights.TelemetryLimitKeysMax, insights.PublicTelemetryPerPeerPerMinute, n)
}

func (s *Server) validateClientErrors(w http.ResponseWriter, items []store.ClientError) bool {
	if len(items) > insights.ClientErrorsPerRequest {
		apiError(w, http.StatusBadRequest, "invalid_client_errors", "Send at most 20 client errors per request.")
		return false
	}
	for _, item := range items {
		if err := item.Validate(); err != nil {
			apiError(w, http.StatusBadRequest, "invalid_client_errors", "Send valid error kinds and bounded diagnostic fields.")
			return false
		}
	}
	return true
}

func (s *Server) saveClientErrors(w http.ResponseWriter, r *http.Request, listener string, items []store.ClientError, admitted int) {
	now := s.now()
	accepted := s.telemetryLimits.Take(now, "client-errors:"+listener, time.Minute, insights.TelemetryLimitKeysMax, insights.ClientErrorsPerMinute, admitted)
	if accepted == 0 {
		writeJSON(w, http.StatusOK, map[string]int{"accepted": 0, "dropped": len(items)})
		return
	}
	count, err := s.Store.RecordClientErrors(r.Context(), store.ClientErrorListenerKey(listener), items[:accepted], now)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"accepted": count, "dropped": len(items) - count})
}
