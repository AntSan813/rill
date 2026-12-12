package api

import (
	"context"
	"errors"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
)

// listeningHeardCoverage adds audible-time suppression only for this listener's
// selection. Readiness regulars retain the store's completion/skip union.
func (s *Server) listeningHeardCoverage(ctx context.Context, listener string, channel domain.Channel) (map[string]bool, error) {
	heard, err := s.Store.HeardCoverage(ctx, listener, channel.ID)
	if err != nil || s.Audio == nil {
		return heard, err
	}
	// Aggregate once for the station, never once per selection candidate. The
	// immutable segment snapshots avoid further queries for recording identity.
	times, err := s.Store.CoverageListeningTimes(ctx, listener, channel.ID)
	if err != nil {
		return nil, err
	}
	for _, value := range times {
		if heard[value.CoverageID] {
			continue
		}
		hosts := value.Segment.Hosts
		if len(hosts) == 0 {
			hosts = channel.Hosts
		}
		asset, err := s.Audio.SegmentAssetContext(ctx, value.Segment, hosts, "")
		if errors.Is(err, audio.ErrNotReady) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// Compare in the asset's seconds: converting duration to milliseconds
		// can round an exact half upward (4.014s -> 4014.0000000000005ms).
		if asset.DurationSeconds > 0 && float64(value.ListenedMS)/1000 >= domain.HeardFraction*asset.DurationSeconds {
			heard[value.CoverageID] = true
		}
	}
	return heard, nil
}
