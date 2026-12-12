package api

import "net/http"

func (s *Server) requestAccess(w http.ResponseWriter, r *http.Request) {
	if !s.accountMode(w) {
		return
	}
	var body struct {
		Email   string `json:"email"`
		Website string `json:"website"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := s.Auth.RequestAccess(r.Context(), body.Email, body.Website, accountPeer(r)); err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

func (s *Server) accessRequests(w http.ResponseWriter, r *http.Request) {
	requests, err := s.Store.AccessRequests(r.Context())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requests)
}

func (s *Server) inviteAccessRequest(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	invitation, err := s.Auth.InviteAccessRequest(r.Context(), accountActor(r), r.PathValue("id"))
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invitation)
}

func (s *Server) dismissAccessRequest(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	request, err := s.Store.DismissAccessRequest(r.Context(), accountActor(r), r.PathValue("id"), s.now())
	if err != nil {
		s.accountError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, request)
}
