package domain

import "time"

const (
	// ReachPoints rewards each additional distinct station-scoped publisher.
	ReachPoints = 1.0
	// ReachCap bounds corroboration credit at four distinct publishers.
	ReachCap = 3
	// FreshPoints makes newly eligible coverage competitive with kind points.
	FreshPoints = 4.0
	// FreshTau decays freshness by one exponential factor each day.
	FreshTau = 24 * time.Hour
	// BreakingPoints adds a bounded boost while coverage is within FreshWindow.
	BreakingPoints = 3.0
	// UnjudgedPoints retains the historical neutral importance for unjudged stories.
	UnjudgedPoints = 2.0
	// HeardFraction is the audible-time threshold against an existing recording's duration.
	HeardFraction = 0.5
)

// treatmentPoints preserves the historical importance scale for each treatment.
var treatmentPoints = map[string]float64{
	"skip":    0,
	"mention": 1.0,
	"segment": 2.6,
	"deep":    4.0,
}
