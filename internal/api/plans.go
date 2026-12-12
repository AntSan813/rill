package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

func planRequired(w http.ResponseWriter, capability plans.Capability) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error": "plan_required", "message": plans.Message(capability),
		"capability": string(capability), "required_tier": string(plans.RequiredTier(capability)),
	})
}

// requirePlan checks product capabilities after the route's account/resource
// checks. Administrators retain explicit operational authority. That exemption
// never applies to automatic work or to another owner's production payer.
func (s *Server) requirePlan(w http.ResponseWriter, r *http.Request, capability plans.Capability) bool {
	allowed, err := s.planAllowed(r, capability)
	if err != nil {
		if errors.Is(err, auth.ErrUnauthorized) {
			apiError(w, http.StatusUnauthorized, "authentication_required", "Sign in with an invited account.")
		} else {
			s.fail(w, err)
		}
		return false
	}
	if !allowed {
		planRequired(w, capability)
	}
	return allowed
}

func (s *Server) planAllowed(r *http.Request, capability plans.Capability) (bool, error) {
	if s.Auth == nil || localAdmin(r) {
		return true, nil
	}
	principal, ok := auth.FromContext(r.Context())
	if !ok {
		return false, auth.ErrUnauthorized
	}
	access, err := s.Store.AccountAccess(r.Context(), principal.AccountID, s.now())
	if err != nil {
		return false, err
	}
	return access.Allows(capability), nil
}

func (s *Server) ownerCapability(ctx context.Context, owner string, capability plans.Capability) error {
	if s.Auth == nil || owner == "" || owner == "system" {
		return nil
	}
	access, err := s.Store.ListenerAccountAccess(ctx, owner, s.now())
	if err != nil {
		return err
	}
	if !access.Allows(capability) {
		return usage.Denied("plan_required")
	}
	return nil
}

func (s *Server) stationProductionCapability(ctx context.Context, station string) error {
	channel, err := s.Store.Channel(ctx, station)
	if err != nil {
		return err
	}
	if channel.AgentSessionStation() {
		return s.Store.AgentProductionCheck(ctx, station, s.now())
	}
	if s.Auth == nil {
		return nil
	}
	return s.ownerCapability(ctx, channel.OwnerID, plans.NewProduction)
}

func (s *Server) requireStationProduction(w http.ResponseWriter, r *http.Request, station string) bool {
	if err := s.stationProductionCapability(r.Context(), station); err != nil {
		s.fail(w, err)
		return false
	}
	return true
}
