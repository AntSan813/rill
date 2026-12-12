package domain

// ReportSources derives the reporting snapshot without changing the stored
// citation pool. Legacy segments without report IDs exclude known memory sources.
func (segment Segment) ReportSources() []Article {
	reports := map[string]bool{}
	for _, id := range segment.ReportIDs {
		reports[id] = true
	}
	background := map[string]bool{}
	for _, memory := range segment.Memories {
		for _, source := range memory.Sources {
			background[source.ID] = true
		}
	}
	sources := []Article{}
	for _, source := range segment.Sources {
		if len(reports) > 0 && !reports[source.ID] || len(reports) == 0 && background[source.ID] {
			continue
		}
		sources = append(sources, source)
	}
	return sources
}
