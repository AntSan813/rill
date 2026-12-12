package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) agentListeningSourceHealth(ctx context.Context, channel domain.Channel, now time.Time) (stationSourceHealth, error) {
	result := stationSourceHealth{State: "not_configured", Connections: []connectionHealth{}}
	source, err := s.Store.AgentSourceHealth(ctx, channel, now)
	if errors.Is(err, store.ErrNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.State = source.Health(now)
	result.Connections = append(result.Connections, connectionHealth{SourceID: "agent-session", State: result.State, LastAttempt: source.LastReceivedAt, LastSuccess: source.LastCollectedAt, NextDue: source.LastCollectedAt.Add(time.Hour)})
	return result, nil
}

// The worker's batch status is operational data. A listener sees only the
// reporting selected by this station, regardless of unrelated fetch failures.
func (s *Server) scopedNewsStatus(r *http.Request, channel domain.Channel, status NewsStatus) (NewsStatus, error) {
	health, err := s.listeningSourceHealth(r.Context(), channel, s.now())
	if err != nil {
		return status, err
	}
	status.FeedErrors, status.Error = []FeedResult{}, ""
	status.Refreshing = false
	status.LastAttempt, status.LastSuccess, status.NextCheck = time.Time{}, time.Time{}, time.Time{}
	if channel.AgentSessionStation() {
		for _, value := range health.Connections {
			status.LastAttempt, status.LastSuccess, status.NextCheck = value.LastAttempt, value.LastSuccess, value.NextDue
		}
		if health.State != "healthy" {
			status.Error = "The private session collector has a source gap. This does not establish that no work occurred; published stories remain available."
		}
		return status, nil
	}
	for _, value := range health.Connections {
		if value.LastAttempt.After(status.LastAttempt) {
			status.LastAttempt = value.LastAttempt
		}
		if value.LastSuccess.After(status.LastSuccess) {
			status.LastSuccess = value.LastSuccess
		}
		if !value.NextDue.IsZero() && (status.NextCheck.IsZero() || value.NextDue.Before(status.NextCheck)) {
			status.NextCheck = value.NextDue
		}
		status.Refreshing = status.Refreshing || value.State == "checking"
		if value.State != "unavailable" {
			continue
		}
		// Public station sharing permits published evidence, not the connector
		// name or URL. Its owner, or an operator for catalog feeds, can identify
		// the failing connection; another listener's own feed stays unnamed.
		if channel.OwnerID == requestActor(r) || localAdmin(r) {
			source, err := s.Store.Source(r.Context(), value.SourceID)
			if err != nil {
				return status, err
			}
			if domain.SourceVisible(source, requestActor(r)) {
				status.FeedErrors = append(status.FeedErrors, FeedResult{Name: source.Name, Error: "Source currently unavailable"})
			}
		}
	}
	if health.State != "healthy" && health.State != "not_applicable" {
		status.Error = "Reporting for this station is temporarily unavailable. Published stories are still available."
	}
	return status, nil
}
