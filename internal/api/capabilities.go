package api

import (
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	ctx := s.pinModels(r.Context())
	text, speech := s.Producer.TextProviderFor(ctx, domain.RoleWriter).Info(), s.Audio.SpeechProvider(ctx).Info()
	recorded := speech.Mode != "unavailable"
	if s.Models != nil {
		for _, identity := range s.Models.SpeechHistory() {
			recorded = recorded || identity.Mode == "generated"
		}
	}
	result := map[string]any{"text": text, "speech": speech, "memory": "local-source-linked", "ai_generated": text.Mode == "generated", "recorded_audio": recorded, "speech_generation_available": speech.Mode == "generated"}
	settings, err := s.Store.DeveloperSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	result["features"] = map[string]bool{"segment_ratings": settings.SegmentRatings}
	if principal, ok := auth.FromContext(r.Context()); ok {
		access, err := s.Store.AccountAccess(r.Context(), principal.AccountID, s.now())
		if err != nil {
			s.fail(w, err)
			return
		}
		result["access"] = access
	}
	writeJSON(w, http.StatusOK, result)
}
