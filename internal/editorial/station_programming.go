package editorial

import (
	"context"
	"sort"

	"github.com/AntSan813/rill/internal/domain"
)

type stationProgrammingReader interface {
	StationProgrammingOverrides(context.Context, string) (domain.StationProgramming, error)
}

func (p *Producer) listeningProgramming(ctx context.Context, channel domain.Channel, values []ListeningCandidate) ([]ListeningCandidate, error) {
	reader, ok := p.Store.(stationProgrammingReader)
	if !channel.ManualPublication() || !ok {
		return values, nil
	}
	programming, err := reader.StationProgrammingOverrides(ctx, channel.ID)
	if err != nil {
		return nil, err
	}
	entries := map[string]domain.StationProgrammingEntry{}
	for _, entry := range programming.Entries {
		entries[entry.PublicationID] = entry
	}
	for i := range values {
		entry, exists := entries[values[i].PublicationID]
		if !exists {
			continue
		}
		// Keep removed coverage in the client's known baseline. Removal and
		// re-enqueue cannot turn an existing publication into a new arrival.
		values[i].ProgrammingExcluded = !entry.Included
		if entry.Included {
			position := entry.Position
			values[i].ProgrammingPosition = &position
		}
	}
	return values, nil
}

// Readiness separates ready playback from pending production. Explicit owner
// entries lead within each group, followed by shared scoring and diversity.
// With no explicit entries this calls the shared ranking helper directly.
func selectListeningRundown(channel domain.Channel, candidates []selected, byCoverage map[string]ListeningCandidate, count int) []selected {
	balanced := channel.CurationSettings().Diversity == "balanced"
	if !channel.ManualPublication() {
		return selectRundown(candidates, count, balanced)
	}
	programmed, ordinary := []selected{}, []selected{}
	for _, choice := range candidates {
		if byCoverage[choice.evidenceKey].ProgrammingPosition != nil {
			programmed = append(programmed, choice)
		} else {
			ordinary = append(ordinary, choice)
		}
	}
	if len(programmed) == 0 {
		return selectRundown(candidates, count, balanced)
	}
	sort.Slice(programmed, func(i, j int) bool {
		a := byCoverage[programmed[i].evidenceKey]
		b := byCoverage[programmed[j].evidenceKey]
		if *a.ProgrammingPosition != *b.ProgrammingPosition {
			return *a.ProgrammingPosition < *b.ProgrammingPosition
		}
		return programmed[i].evidenceKey < programmed[j].evidenceKey
	})
	programmed = programmed[:min(count, len(programmed))]
	return append(programmed, selectRundown(ordinary, count-len(programmed), balanced)...)
}
