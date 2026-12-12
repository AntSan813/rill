// Package limits holds the shared editorial bounds without service dependencies.
package limits

const (
	// ScriptWordCeiling bounds a recording to ten minutes at 150 words/minute; longer pieces need chapters.
	ScriptWordCeiling = 1500
	// EvidenceWordMultiple permits explanation without padding beyond twice the unique reporting words.
	EvidenceWordMultiple = 2
	// EvidenceFloorWords leaves room for a minimal quick take from one short excerpt.
	EvidenceFloorWords = 120
	// MaxScriptTurns bounds ten-minute conversations at roughly thirty words per turn.
	MaxScriptTurns = 48
	// MaxGeneratedScriptTurns preserves the legacy frozen-job and creator-authored turn contract.
	MaxGeneratedScriptTurns = 24
	// QuickTakeMaxWords bounds the format to about seventy-five seconds at 150 words/minute.
	QuickTakeMaxWords = 190
	// RecentFormatsShown offers enough history to discourage repeats without forced variety.
	RecentFormatsShown = 3
	// FormatReasonMaxRunes bounds stored explanations without discarding a paid script.
	FormatReasonMaxRunes = 300
	// SpeechChunkWords keeps each dialogue request near the measured single-request range.
	SpeechChunkWords = 600
	// DeveloperShortWords retains the explicit emergency Short-only production control.
	DeveloperShortWords = 180
	// ThinEvidenceCharacters retains the existing threshold for uncaptured excerpts.
	ThinEvidenceCharacters = 1500
	// RichEvidenceCharacters retains the existing unique-reporting richness threshold.
	RichEvidenceCharacters = 6000
	// RichCapturedSources retains the existing two-captured-report richness threshold.
	RichCapturedSources = 2
)
