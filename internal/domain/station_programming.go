package domain

import (
	"fmt"
	"sort"
	"strings"
)

const StationProgrammingLimit = 1000

// StationProgramming changes future listener selection without changing a
// publication, its age, coverage, or historical availability. No entry means
// the station's ordinary selection policy continues to apply.
type StationProgramming struct {
	StationID string                    `json:"station_id"`
	Revision  int                       `json:"revision"`
	Entries   []StationProgrammingEntry `json:"entries"`
}

// A removed entry is an exact-publication tombstone, not a withdrawal. A later
// publication has its own identity and still obeys equivalent heard coverage.
type StationProgrammingEntry struct {
	ID            string `json:"id"`
	PublicationID string `json:"publication_id"`
	Position      int    `json:"position"`
	Included      bool   `json:"included"`
}

type StationProgrammingRequest struct {
	RequestID        string   `json:"request_id"`
	ExpectedRevision int      `json:"expected_revision"`
	Action           string   `json:"action"`
	PublicationID    string   `json:"publication_id,omitempty"`
	EntryIDs         []string `json:"entry_ids,omitempty"`
}

func StationProgrammingEntryID(station, publication string) string {
	return Hash("station-programming-entry-v1", station, publication)
}

// Validate is independent of authorization, publication eligibility and the
// current revision, which are checked at the store boundary.
func (request StationProgrammingRequest) Validate() error {
	if strings.TrimSpace(request.RequestID) == "" || len(request.RequestID) > 128 {
		return fmt.Errorf("provide a programming request id within 128 characters")
	}
	if request.ExpectedRevision < 0 {
		return fmt.Errorf("provide a nonnegative programming revision")
	}
	switch request.Action {
	case "enqueue", "remove":
		if request.PublicationID == "" || len(request.EntryIDs) != 0 {
			return fmt.Errorf("provide only the exact publication id for enqueue or remove")
		}
	case "reorder":
		if request.PublicationID != "" || len(request.EntryIDs) > StationProgrammingLimit {
			return fmt.Errorf("provide only the complete active entry order, within %d entries", StationProgrammingLimit)
		}
		seen := map[string]bool{}
		for _, id := range request.EntryIDs {
			if id == "" || seen[id] {
				return fmt.Errorf("the entry order must contain unique nonempty ids")
			}
			seen[id] = true
		}
	default:
		return fmt.Errorf("choose enqueue, remove or reorder")
	}
	return nil
}

// PlanStationProgramming is a pure membership/order operation on an already
// authorized station and publication. Explicit order is used only within the
// listener's existing priority classes, never as a freshness or replay signal.
func PlanStationProgramming(current StationProgramming, request StationProgrammingRequest) (StationProgramming, error) {
	if err := request.Validate(); err != nil {
		return current, err
	}
	next := current
	next.Entries = append([]StationProgrammingEntry{}, current.Entries...)
	active := 0
	index := -1
	for i, entry := range next.Entries {
		if entry.Included {
			active++
		}
		if entry.PublicationID == request.PublicationID {
			index = i
		}
	}
	switch request.Action {
	case "enqueue":
		if index >= 0 && next.Entries[index].Included {
			return next, nil
		}
		if active >= StationProgrammingLimit {
			return current, fmt.Errorf("a running order supports at most %d active entries", StationProgrammingLimit)
		}
		entry := StationProgrammingEntry{ID: StationProgrammingEntryID(current.StationID, request.PublicationID), PublicationID: request.PublicationID, Position: active, Included: true}
		if index >= 0 {
			next.Entries[index] = entry
		} else {
			next.Entries = append(next.Entries, entry)
		}
	case "remove":
		if index >= 0 && !next.Entries[index].Included {
			return next, nil
		}
		if index >= 0 {
			next.Entries[index].Included = false
			next.Entries[index].Position = -1
		} else {
			next.Entries = append(next.Entries, StationProgrammingEntry{ID: StationProgrammingEntryID(current.StationID, request.PublicationID), PublicationID: request.PublicationID, Position: -1})
		}
	case "reorder":
		if len(request.EntryIDs) != active {
			return current, fmt.Errorf("the entry order must contain every active entry exactly once")
		}
		positions := map[string]int{}
		for i, id := range request.EntryIDs {
			positions[id] = i
		}
		changed := false
		for i, entry := range next.Entries {
			if !entry.Included {
				continue
			}
			position, ok := positions[entry.ID]
			if !ok {
				return current, fmt.Errorf("the entry order must contain every active entry exactly once")
			}
			changed = changed || position != entry.Position
			next.Entries[i].Position = position
		}
		if !changed {
			return next, nil
		}
	}
	sort.Slice(next.Entries, func(i, j int) bool {
		a, b := next.Entries[i], next.Entries[j]
		if a.Included != b.Included {
			return a.Included
		}
		if a.Included && a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.ID < b.ID
	})
	position := 0
	for i := range next.Entries {
		if next.Entries[i].Included {
			next.Entries[i].Position = position
			position++
		}
	}
	next.Revision++
	return next, nil
}
