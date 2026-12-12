package api

import (
	"crypto/rand"
	"encoding/hex"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"net/http"
	"strings"
)

func (s *Server) registerStorylineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/channels/{id}/storyline-options", s.creatorStorylineOptions)
	mux.HandleFunc("POST /v1/channels/{id}/storyline-drafts", s.creatorStorylineDraft)
}
func (s *Server) creatorStorylineOptions(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok {
		return
	}
	station, err := s.Store.Channel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if station.OwnerID != actor || !station.ManualPublication() || station.SourceMode == domain.SourcesOriginalOnly {
		apiError(w, 404, "not_found", "This creator grouping is unavailable to your account.")
		return
	}
	stories, err := s.Store.StoriesForChannel(r.Context(), station)
	if err != nil {
		s.fail(w, err)
		return
	}
	// The owner sees their chosen evidence; another listener cannot inspect
	// mutable grouping inputs by guessing this endpoint.
	writeJSON(w, 200, stories)
}
func (s *Server) creatorStorylineDraft(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.creatorActor(w, r)
	if !ok || !s.requirePlan(w, r, plans.WriteScripts) {
		return
	}
	var body struct {
		Question        string   `json:"question"`
		StoryIDs        []string `json:"story_ids"`
		SettingsVersion int      `json:"settings_version"`
	}
	if !decode(w, r, &body) {
		return
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		s.fail(w, err)
		return
	}
	value, err := s.Store.CreatorFrameDraft(r.Context(), r.PathValue("id"), "draft-"+hex.EncodeToString(nonce[:]), strings.TrimSpace(body.Question), body.StoryIDs, body.SettingsVersion, actor, localAdmin(r), s.now())
	if err != nil {
		s.creatorFailure(w, err)
		return
	}
	writeJSON(w, 201, s.draftView(value, r))
}
