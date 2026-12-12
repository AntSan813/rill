package api

import (
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

type onboardingResponse struct {
	domain.Onboarding
	Topics    []domain.Topic             `json:"topics"`
	Stations  []domain.OnboardingStation `json:"stations"`
	CanCreate bool                       `json:"can_create"`
}

func (s *Server) registerOnboardingRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/listeners/{id}/onboarding", s.listenerOnboarding)
	mux.HandleFunc("POST /v1/listeners/{id}/onboarding/{flow}", s.updateOnboarding)
}

// Personal first-use guidance uses current product access even for an operator.
// Administrator authority over other resources cannot attach them to this
// account's onboarding or give a Free account station-creation guidance.
func (s *Server) onboardingCanCreate(r *http.Request) (bool, error) {
	if s.Auth == nil {
		return true, nil
	}
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return false, auth.ErrUnauthorized
	}
	access, err := s.Store.AccountAccess(r.Context(), principal.AccountID, s.now())
	return access.Allows(plans.CreateStations), err
}

func (s *Server) writeOnboarding(w http.ResponseWriter, r *http.Request, value domain.Onboarding) {
	topics, err := s.Store.Topics(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	canCreate, err := s.onboardingCanCreate(r)
	if err != nil {
		s.onboardingFailure(w, err)
		return
	}
	response := onboardingResponse{Onboarding: value, Topics: []domain.Topic{}, Stations: domain.StarterStations(channels, topics, value.Listening.Choices.TopicIDs), CanCreate: canCreate}
	for _, topic := range topics {
		if topic.Enabled {
			response.Topics = append(response.Topics, topic)
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) listenerOnboarding(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	value, err := s.Store.Onboarding(r.Context(), r.PathValue("id"), s.Producer.SnapshotChannel().Hosts)
	if err != nil {
		s.onboardingFailure(w, err)
		return
	}
	s.writeOnboarding(w, r, value)
}

func (s *Server) onboardingFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrOnboardingChanged):
		apiError(w, http.StatusConflict, "onboarding_changed", "This guidance changed on another device. Reload its saved progress before updating.")
	case errors.Is(err, domain.ErrOnboardingInvalid):
		apiError(w, http.StatusBadRequest, "invalid_onboarding", err.Error())
	case errors.Is(err, store.ErrOnboardingPlanRequired):
		planRequired(w, plans.CreateStations)
	case errors.Is(err, auth.ErrUnauthorized):
		apiError(w, http.StatusUnauthorized, "authentication_required", "Sign in with an invited account.")
	default:
		s.fail(w, err)
	}
}

func (s *Server) onboardingHosts(r *http.Request, choices *domain.CreationOnboardingChoices) error {
	channel := s.Producer.SnapshotChannel()
	if choices.StationID != "" {
		value, err := s.Store.Channel(r.Context(), choices.StationID)
		if err != nil {
			return err
		}
		if value.OwnerID != r.PathValue("id") || value.OwnerID == "system" {
			return store.ErrNotFound
		}
		channel = value
	}
	edits := make([]hostVoice, 0, len(choices.Hosts))
	for _, host := range choices.Hosts {
		name, role, personality := host.Name, host.Role, host.Personality
		edits = append(edits, hostVoice{ID: host.ID, Voice: host.Voice, Delivery: host.Delivery, Name: &name, Role: &role, Personality: &personality})
	}
	hosts, err := s.voiceHosts(r.Context(), channel, edits, true)
	if err != nil {
		return errors.Join(domain.ErrOnboardingInvalid, err)
	}
	choices.Hosts = hosts
	return nil
}

func (s *Server) updateOnboarding(w http.ResponseWriter, r *http.Request) {
	if !matchingListener(w, r) {
		return
	}
	flow := r.PathValue("flow")
	if flow != domain.OnboardingListening && flow != domain.OnboardingCreation {
		apiError(w, http.StatusNotFound, "not_found", "Choose listening or creation guidance.")
		return
	}
	var body domain.OnboardingUpdate
	if !decode(w, r, &body) {
		return
	}
	if flow == domain.OnboardingCreation && body.Action != "dismiss" {
		allowed, err := s.onboardingCanCreate(r)
		if err != nil {
			s.onboardingFailure(w, err)
			return
		}
		if !allowed {
			planRequired(w, plans.CreateStations)
			return
		}
	}
	if body.Creation != nil {
		if err := s.onboardingHosts(r, body.Creation); err != nil {
			s.onboardingFailure(w, err)
			return
		}
	}
	accountID := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		accountID = principal.AccountID
	}
	value, err := s.Store.SaveOnboarding(r.Context(), r.PathValue("id"), accountID, flow, body, s.Producer.SnapshotChannel().Hosts, s.now())
	if err != nil {
		s.onboardingFailure(w, err)
		return
	}
	s.writeOnboarding(w, r, value)
}
