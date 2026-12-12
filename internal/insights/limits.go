package insights

import "time"

const (
	// InsightQueryConcurrency matches the store pool while bounding dashboard SQL work.
	InsightQueryConcurrency = 4
	// InsightClockIndexMargin admits legacy offset dates and variable fractional edges.
	InsightClockIndexMargin = 24*time.Hour + time.Second
	// InsightRollupInterval refreshes trends without competing with interactive work.
	InsightRollupInterval = 15 * time.Minute
	// InsightRollupRecomputeDays includes recent late-arriving records on every pass.
	InsightRollupRecomputeDays = 2
	// InsightRollupBackfillDays bounds the initial history scan to a little over one year.
	InsightRollupBackfillDays = 400
	// SmallSampleBelow avoids suggesting stable percentiles from a handful of observations.
	SmallSampleBelow = 20
	// InsightRecordsPageMax bounds the amount of drill-down data returned at once.
	InsightRecordsPageMax = 100
	// InsightWindowMaxDays bounds interactive work and comparison windows.
	InsightWindowMaxDays = 400
	// InsightAnnotationLabelMax keeps chart labels concise.
	InsightAnnotationLabelMax = 120
	// InsightAnnotationRefMax bounds release and external references.
	InsightAnnotationRefMax = 200
	// InsightCursorBytesMax bounds decoded keyset cursor parsing to a small envelope.
	InsightCursorBytesMax = 2048
	// PlayIDMax bounds occurrence keys and anonymous device identifiers.
	PlayIDMax = 64
	// PlaySessionIDMax matches the existing heartbeat session identifier contract.
	PlaySessionIDMax = 80
	// PlayTimezoneMax bounds IANA location names accepted from browsers.
	PlayTimezoneMax = 64
	// PlayClockMaxMS permits long recordings while rejecting implausible media clocks.
	PlayClockMaxMS = int64(6 * time.Hour / time.Millisecond)
	// PlayPositionToleranceMS allows small browser media-clock rounding differences.
	PlayPositionToleranceMS = int64(2000)
	// PlayCoverageBands keeps occurrence coverage compact and comparable across durations.
	PlayCoverageBands = 20
	// PlayCoveredMaskMax allows exactly one bit per coverage band.
	PlayCoveredMaskMax = (1 << PlayCoverageBands) - 1
	// PublicTelemetryPerPeerPerMinute bounds combined anonymous plays and error items per peer.
	PublicTelemetryPerPeerPerMinute = 60
	// TelemetryLimitKeysMax bounds telemetry memory independently of account admission.
	TelemetryLimitKeysMax = 4096
	// PublicPlaysPerMinute bounds anonymous play receipts per device.
	PublicPlaysPerMinute = 30
	// ClientErrorsPerRequest bounds each browser error batch.
	ClientErrorsPerRequest = 20
	// ClientErrorsPerMinute prevents one failing browser from flooding retained errors.
	ClientErrorsPerMinute = 30
	// ClientErrorBuildMax bounds release labels without retaining arbitrary payloads.
	ClientErrorBuildMax = 40
	// ClientErrorNameMax bounds ASCII error-constructor identifiers.
	ClientErrorNameMax = 40
	// ClientErrorCodeMax bounds machine-readable failure codes.
	ClientErrorCodeMax = 40
	// ClientErrorFrameMax bounds the single public asset frame retained per error.
	ClientErrorFrameMax = 120
	// ClientErrorRouteMax bounds route templates, never concrete URLs.
	ClientErrorRouteMax = 80
	// ClientErrorAssetHashLength matches Vite's current eight-character JS hashes.
	ClientErrorAssetHashLength = 8
	// ClientErrorFingerprintHexLength keeps stable error groups compact.
	ClientErrorFingerprintHexLength = 16
	// PlaysRetentionDays retains occurrence and hourly history for thirteen months.
	PlaysRetentionDays = 396
	// ClientErrorsRetentionDays bounds diagnostic retention to ninety days.
	ClientErrorsRetentionDays = 90
	// InsightPruneBatchSize bounds deletions per new table in each leader maintenance pass.
	InsightPruneBatchSize = 1000
)
