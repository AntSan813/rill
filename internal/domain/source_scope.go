package domain

// These are conservative working limits for owned anonymous sources. They are
// acquisition controls, not commercial quotas or a bound on provider spend.
// OwnedSourceLimit bounds per-owner acquisition work across all connector kinds.
const OwnedSourceLimit = 10
const OwnedSourceMinIntervalMinutes = 15

// WebsiteMinIntervalMinutes avoids repeatedly scraping a listing during the hour.
const WebsiteMinIntervalMinutes = 60

// SourceVisible concerns connector configuration, not publication audiences.
// A listener's own feed is theirs alone: administrator authority covers the
// shared catalog, never another listener's connectors.
func SourceVisible(source Source, actor string) bool {
	return AcquisitionScopeUsable(source.OwnerID, actor)
}

func SourceEditable(source Source, actor string, admin bool) bool {
	return source.OwnerID == "" && admin || actor != "" && source.OwnerID == actor
}

// SourceUsable is determined by the station owner. A listener's identity and
// operator role cannot make another owner's connector eligible for production.
func SourceUsable(source Source, stationOwner string) bool {
	return source.Enabled && AcquisitionScopeUsable(source.OwnerID, stationOwner)
}

func AcquisitionScopeUsable(scope, owner string) bool {
	return scope == "" || (owner != "" && scope == owner)
}

func ReportingUsable(story Story, stationOwner string) bool {
	return SharedReporting(story) && AcquisitionScopeUsable(story.AcquisitionScope, stationOwner)
}
