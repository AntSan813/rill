package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

const modelInstructionHistoryLimit = 5

type modelInstructionRevision struct {
	Revision               int64     `json:"revision"`
	At                     time.Time `json:"at"`
	ActorID                string    `json:"actor_id"`
	ActorLabel             string    `json:"actor_label"`
	AdditionalInstructions string    `json:"additional_instructions"`
}

func (s *Server) modelInstructionHistory(ctx context.Context) (map[domain.AIRole][]modelInstructionRevision, error) {
	revisions, err := s.Store.SystemSettingsRevisions(ctx, store.ProductionModelsSetting, 50)
	if err != nil {
		return nil, err
	}
	states := make([]domain.ModelState, len(revisions))
	for i, revision := range revisions {
		if err := json.Unmarshal(revision.Data, &states[i]); err != nil {
			return nil, err
		}
	}
	history := map[domain.AIRole][]modelInstructionRevision{}
	for _, role := range domain.TextRoles() {
		history[role] = []modelInstructionRevision{}
	}
	labels := map[string]string{"local-admin": "Local administrator"}
	for i, revision := range revisions {
		var previous domain.ModelState
		if i+1 < len(revisions) && revisions[i+1].Revision == revision.Revision-1 {
			previous = states[i+1]
		} else if revision.Revision != 2 {
			// Without its predecessor, an old text cannot be attributed to this save.
			continue
		}
		for _, role := range domain.TextRoles() {
			text := states[i].Roles[role].AdditionalInstructions
			if text == previous.Roles[role].AdditionalInstructions || len(history[role]) >= modelInstructionHistoryLimit {
				continue
			}
			label, known := labels[revision.ActorID]
			if !known {
				label = revision.ActorID
				account, err := s.Store.Account(ctx, revision.ActorID)
				if err != nil && !errors.Is(err, auth.ErrAccountNotFound) {
					return nil, err
				}
				if err == nil && account.Handle != "" {
					label = account.Handle
				}
				labels[revision.ActorID] = label
			}
			history[role] = append(history[role], modelInstructionRevision{Revision: revision.Revision, At: revision.At, ActorID: revision.ActorID, ActorLabel: label, AdditionalInstructions: text})
		}
	}
	return history, nil
}
