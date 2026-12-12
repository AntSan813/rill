package api

import (
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// sourcePollFloor applies Website pacing across offset topic connections. Both
// fetch admission and worker wake timing use the same persisted attempt clock.
func sourcePollFloor(source domain.Source, connections []domain.Connection) time.Time {
	if source.Kind != "website" {
		return time.Time{}
	}
	var latest time.Time
	for _, connection := range connections {
		if connection.SourceID == source.ID && connection.LastAttempt.After(latest) {
			latest = connection.LastAttempt
		}
	}
	if latest.IsZero() {
		return time.Time{}
	}
	return latest.Add(time.Duration(domain.WebsiteMinIntervalMinutes) * time.Minute)
}
