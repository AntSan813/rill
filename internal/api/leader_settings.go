package api

import (
	"context"
	"time"

	"github.com/AntSan813/rill/internal/credentials"
)

// RestoreLeaderModels refreshes the standby from durable settings before its
// first background job. Registration can append a revision, so it belongs to
// leadership rather than standby startup. Share the settings save mutex to
// avoid replacing a model/provider save handled by this process during takeover.
func (s *Server) RestoreLeaderModels(ctx context.Context, at time.Time) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	entries, err := credentials.LoadProviders(ctx, s.Store)
	if err != nil {
		return err
	}
	settings, state, err := s.Store.ModelSettings(ctx)
	if err != nil {
		return err
	}
	if err := s.Models.RestoreSaved(settings, state, entries); err != nil {
		return err
	}
	pair := s.Models.Current()
	settings, state, err = s.Store.ReconcileModelIdentity(ctx, pair.Revision, pair.Speech.Info(), at)
	if err != nil {
		return err
	}
	s.Models.Publish(settings.Revision, pair, state.SpeechIdentities)
	return nil
}
