package domain

import (
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"time"
)

const (
	// FreshWindow bounds breaking and ahead preparation and marks older coverage.
	FreshWindow = 24 * time.Hour
	// IdleRefresh limits optional buffer refreshes while a station has no active listener.
	IdleRefresh = 2 * time.Hour
	// ReadinessReadyMargin retains recordings near the target to avoid ranking churn.
	ReadinessReadyMargin = 2
	// ReadinessLoopInterval bounds wake latency when another process receives listening activity.
	ReadinessLoopInterval = 30 * time.Second
	// AheadStoryEstimate reserves room for the measured mean cost of preparing one story, in micro-USD.
	AheadStoryEstimate int64 = 160_000
	// AheadDailyPaceMultiplier allows a daily burst while spreading ahead spending across the week.
	AheadDailyPaceMultiplier int64 = 2
	// ReadinessWeekDays divides a weekly ahead share into even calendar-day allowances.
	ReadinessWeekDays int64 = 7
	// ListeningNowWindow tolerates a missed heartbeat without treating an active listener as idle.
	ListeningNowWindow = 2 * time.Minute
	// ReadinessIdleWindow preserves the full target for a day after audible listening.
	ReadinessIdleWindow = 24 * time.Hour
	// ReadinessQuietWindow keeps one story ready for returning weekly listeners.
	ReadinessQuietWindow = 7 * ReadinessIdleWindow
	// AlwaysReadyStop prevents preparing ahead indefinitely for an abandoned station.
	AlwaysReadyStop = 30 * ReadinessIdleWindow
	// UsualTuneHistoryWindow uses the latest two weeks to estimate a recurring listening hour.
	UsualTuneHistoryWindow = 14 * ReadinessIdleWindow
	// UsualTuneLead restores the full target an hour before regular listeners usually arrive.
	UsualTuneLead = time.Hour
	// UsualTuneMinDays avoids inferring a routine from several sessions on only one or two days.
	UsualTuneMinDays = 3
	// RegularsWindow limits the usual-hour sample to listeners active in the latest week.
	RegularsWindow = ReadinessQuietWindow
	// RegularsLimit bounds the listener history needed to estimate a station's routine.
	RegularsLimit = 20
	// ReadinessMaxStories bounds the number of stories any preset may keep ready.
	ReadinessMaxStories = 5
	// ReadinessMinStories keeps an explicit story target useful when preparation is enabled.
	ReadinessMinStories = 1
	// AlwaysReadyTarget gives the around-the-clock preset the largest allowed ready buffer.
	AlwaysReadyTarget = ReadinessMaxStories
	// WhenListeningTarget keeps a short listening run ready without filling a whole queue.
	WhenListeningTarget = 3
	// QuietReadyTarget preserves one quick start while a station is quiet.
	QuietReadyTarget = 1
	// AheadShare reserves half the weekly allowance for listener-requested work by default.
	AheadShare = 0.5
	// ReadinessMinAheadShare permits disabling ahead spending without changing the preset.
	ReadinessMinAheadShare = 0.0
	// ReadinessMaxAheadShare prevents reserving more than the complete weekly allowance.
	ReadinessMaxAheadShare = 1.0
	// ReadinessShortIdleWindow offers a lower-waste alternative to the default full-target window.
	ReadinessShortIdleWindow = 3 * time.Hour
	// ReadinessLongIdleWindow supports stations with less frequent listening routines.
	ReadinessLongIdleWindow = 3 * ReadinessIdleWindow
)

type ReadinessPreset string

const (
	ReadinessAlwaysReady   ReadinessPreset = "always_ready"
	ReadinessWhenListening ReadinessPreset = "when_listening"
	ReadinessOnPlay        ReadinessPreset = "on_play"
)

const (
	ReadinessUpdateWhenListening = "when_listening"
	ReadinessUpdateImmediately   = "immediately"
)

// ReadinessSettings lives in separate revisions, never in Channel or recording identity.
type ReadinessSettings struct {
	Preset    ReadinessPreset     `json:"preset"`
	Customize *ReadinessCustomize `json:"customize,omitempty"`
}

// Optional fields retain preset defaults when omitted. Explicit zero days means
// no one-story quiet period; an explicit zero share disables ahead spending.
type ReadinessCustomize struct {
	StoriesKeptReady *int     `json:"stories_kept_ready,omitempty"`
	KeepReadyHours   *int     `json:"keep_ready_hours,omitempty"`
	KeepOneReadyDays *int     `json:"keep_one_ready_days,omitempty"`
	UpdateWhen       string   `json:"update_when,omitempty"`
	AheadShare       *float64 `json:"ahead_share,omitempty"`
}

// ReadinessPolicy resolves a preset and optional overrides without changing the
// saved settings.
type ReadinessPolicy struct {
	Preset           ReadinessPreset
	StoriesKeptReady int
	KeepReadyFor     time.Duration
	KeepOneReadyFor  time.Duration
	UpdateWhen       string
	AheadShare       float64
}

func DefaultReadinessSettings() ReadinessSettings {
	return ReadinessSettings{Preset: ReadinessWhenListening}
}

// EffectiveReadinessPolicy uses the default for omitted or unrecognized presets
// on reads; writes must pass Validate before persistence.
func EffectiveReadinessPolicy(settings ReadinessSettings) ReadinessPolicy {
	policy := ReadinessPolicy{
		Preset:           settings.Preset,
		StoriesKeptReady: WhenListeningTarget,
		KeepReadyFor:     ReadinessIdleWindow,
		KeepOneReadyFor:  ReadinessQuietWindow,
		UpdateWhen:       ReadinessUpdateWhenListening,
		AheadShare:       AheadShare,
	}
	switch policy.Preset {
	case ReadinessAlwaysReady:
		policy.StoriesKeptReady = AlwaysReadyTarget
	case ReadinessOnPlay:
		policy.StoriesKeptReady = 0
	default:
		policy.Preset = ReadinessWhenListening
	}
	if custom := settings.Customize; custom != nil {
		if custom.StoriesKeptReady != nil && policy.Preset != ReadinessOnPlay {
			policy.StoriesKeptReady = *custom.StoriesKeptReady
		}
		if custom.KeepReadyHours != nil {
			policy.KeepReadyFor = time.Duration(*custom.KeepReadyHours) * time.Hour
		}
		if custom.KeepOneReadyDays != nil {
			policy.KeepOneReadyFor = time.Duration(*custom.KeepOneReadyDays) * ReadinessIdleWindow
		}
		if custom.UpdateWhen != "" {
			policy.UpdateWhen = custom.UpdateWhen
		}
		if custom.AheadShare != nil {
			policy.AheadShare = *custom.AheadShare
		}
	}
	return policy
}

// ReadinessValidationError identifies an editable field without echoing input.
type ReadinessValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (err *ReadinessValidationError) Error() string { return err.Field + ": " + err.Message }

func invalidReadinessField(field, message string) error {
	return &ReadinessValidationError{Field: field, Message: message}
}

// Validate requires an explicit supported preset for writes. Customize choices
// match the adopted settings design.
func (settings ReadinessSettings) Validate() error {
	switch settings.Preset {
	case ReadinessAlwaysReady, ReadinessWhenListening, ReadinessOnPlay:
	default:
		return invalidReadinessField("preset", "must be always_ready, when_listening or on_play")
	}
	custom := settings.Customize
	if custom == nil {
		return nil
	}
	if stories := custom.StoriesKeptReady; stories != nil && (*stories < ReadinessMinStories || *stories > ReadinessMaxStories) {
		return invalidReadinessField("customize.stories_kept_ready", fmt.Sprintf("must be between %d and %d", ReadinessMinStories, ReadinessMaxStories))
	}
	if hours := custom.KeepReadyHours; hours != nil && *hours != int(ReadinessShortIdleWindow/time.Hour) && *hours != int(ReadinessIdleWindow/time.Hour) && *hours != int(ReadinessLongIdleWindow/time.Hour) {
		return invalidReadinessField("customize.keep_ready_hours", fmt.Sprintf("must be %d, %d or %d", int(ReadinessShortIdleWindow/time.Hour), int(ReadinessIdleWindow/time.Hour), int(ReadinessLongIdleWindow/time.Hour)))
	}
	if days := custom.KeepOneReadyDays; days != nil && *days != 0 && *days != int(ReadinessQuietWindow/ReadinessIdleWindow) && *days != int(AlwaysReadyStop/ReadinessIdleWindow) {
		return invalidReadinessField("customize.keep_one_ready_days", fmt.Sprintf("must be 0, %d or %d", int(ReadinessQuietWindow/ReadinessIdleWindow), int(AlwaysReadyStop/ReadinessIdleWindow)))
	}
	if custom.UpdateWhen != "" && custom.UpdateWhen != ReadinessUpdateWhenListening && custom.UpdateWhen != ReadinessUpdateImmediately {
		return invalidReadinessField("customize.update_when", "must be when_listening or immediately")
	}
	if share := custom.AheadShare; share != nil && (math.IsNaN(*share) || math.IsInf(*share, 0) || *share < ReadinessMinAheadShare || *share > ReadinessMaxAheadShare) {
		return invalidReadinessField("customize.ahead_share", "must be a finite fraction between 0 and 1")
	}
	return nil
}

type ReadinessStage string

const (
	ReadinessListeningNow ReadinessStage = "listening_now"
	ReadinessIdle         ReadinessStage = "idle"
	ReadinessQuiet        ReadinessStage = "quiet"
	ReadinessAsleep       ReadinessStage = "asleep"
)

// ReadinessSession carries audible session history without storage or clock I/O.
type ReadinessSession struct {
	ListenerID string
	StartedAt  time.Time
	UpdatedAt  time.Time
	ListenedMS int64
	Ended      bool
}

// ReadinessStageFor measures elapsed time from the latest audible session.
// Ended sessions count toward recency but cannot mean somebody is listening now.
func ReadinessStageFor(settings ReadinessSettings, sessions []ReadinessSession, now time.Time) ReadinessStage {
	var latest time.Time
	listeningNow := false
	for _, session := range sessions {
		if !readinessAudibleSessionAt(session, now) {
			continue
		}
		if session.UpdatedAt.After(latest) {
			latest = session.UpdatedAt
		}
		if !session.Ended && now.Sub(session.UpdatedAt) <= ListeningNowWindow {
			listeningNow = true
		}
	}
	if latest.IsZero() || now.Sub(latest) >= AlwaysReadyStop {
		return ReadinessAsleep
	}
	if listeningNow {
		return ReadinessListeningNow
	}
	policy := EffectiveReadinessPolicy(settings)
	age := now.Sub(latest)
	if age <= policy.KeepReadyFor {
		return ReadinessIdle
	}
	if policy.Preset == ReadinessAlwaysReady || age <= policy.KeepOneReadyFor {
		return ReadinessQuiet
	}
	return ReadinessAsleep
}

// ReadinessTarget reports the desired ahead buffer for a station's current stage.
func ReadinessTarget(settings ReadinessSettings, stage ReadinessStage, now time.Time, usualHour *int, zone *time.Location) int {
	policy := EffectiveReadinessPolicy(settings)
	if stage == ReadinessAsleep || policy.Preset == ReadinessOnPlay {
		return 0
	}
	switch stage {
	case ReadinessListeningNow, ReadinessIdle:
		return policy.StoriesKeptReady
	case ReadinessQuiet:
		if policy.Preset == ReadinessAlwaysReady || readinessBeforeUsualHour(now, usualHour, zone) {
			return policy.StoriesKeptReady
		}
		return QuietReadyTarget
	default:
		return 0
	}
}

func readinessBeforeUsualHour(now time.Time, usualHour *int, zone *time.Location) bool {
	if usualHour == nil || *usualHour < 0 || *usualHour >= int(ReadinessIdleWindow/time.Hour) {
		return false
	}
	if zone == nil {
		zone = time.UTC
	}
	return now.Add(UsualTuneLead).In(zone).Hour() == *usualHour
}

// UsualTuneInHour chooses the most frequent session-start hour in the weekly
// limit's timezone, with lowest-hour tie breaking. Its winning hour must occur on
// at least three distinct local dates. Only the most recently active regulars'
// sessions contribute, so a past listener cannot establish today's routine.
func UsualTuneInHour(sessions []ReadinessSession, now time.Time, zone *time.Location) *int {
	if zone == nil {
		zone = time.UTC
	}
	const hoursPerDay = int(ReadinessIdleWindow / time.Hour)
	var counts [hoursPerDay]int
	var days [hoursPerDay]map[string]struct{}
	cutoff := now.Add(-UsualTuneHistoryWindow)
	regulars := ReadinessRegulars(sessions, now)
	for _, session := range sessions {
		if !regulars[session.ListenerID] || !readinessAudibleSessionAt(session, now) || session.StartedAt.IsZero() || session.StartedAt.Before(cutoff) {
			continue
		}
		local := session.StartedAt.In(zone)
		hour := local.Hour()
		counts[hour]++
		if days[hour] == nil {
			days[hour] = make(map[string]struct{})
		}
		days[hour][local.Format("2006-01-02")] = struct{}{}
	}
	winner := 0
	for hour := 1; hour < len(counts); hour++ {
		if counts[hour] > counts[winner] {
			winner = hour
		}
	}
	if len(days[winner]) < UsualTuneMinDays {
		return nil
	}
	return &winner
}

// ReadinessRegulars selects the bounded most recently audible listeners used by
// both the usual tune-in estimate and ahead-preparation heard overlap.
func ReadinessRegulars(sessions []ReadinessSession, now time.Time) map[string]bool {
	latest := make(map[string]time.Time)
	cutoff := now.Add(-RegularsWindow)
	for _, session := range sessions {
		if session.ListenerID == "" || !readinessAudibleSessionAt(session, now) || session.UpdatedAt.Before(cutoff) {
			continue
		}
		if session.UpdatedAt.After(latest[session.ListenerID]) {
			latest[session.ListenerID] = session.UpdatedAt
		}
	}
	listeners := make([]string, 0, len(latest))
	for listenerID := range latest {
		listeners = append(listeners, listenerID)
	}
	sort.Slice(listeners, func(i, j int) bool {
		if latest[listeners[i]].Equal(latest[listeners[j]]) {
			return listeners[i] < listeners[j]
		}
		return latest[listeners[i]].After(latest[listeners[j]])
	})
	if len(listeners) > RegularsLimit {
		listeners = listeners[:RegularsLimit]
	}
	regulars := make(map[string]bool, len(listeners))
	for _, listenerID := range listeners {
		regulars[listenerID] = true
	}
	return regulars
}

func readinessAudibleSessionAt(session ReadinessSession, now time.Time) bool {
	return session.ListenedMS > 0 && !session.UpdatedAt.IsZero() && !session.UpdatedAt.After(now) && !session.StartedAt.After(now)
}

// ReadinessBudget uses integer micro-USD throughout. Unknown spend is handled by
// the caller; negative inputs and invalid shares cannot enable paid work.
type ReadinessBudget struct {
	ShareMicroUSD     int64
	DailyPaceMicroUSD int64
	CanPrepare        bool
}

// ReadinessAheadBudget checks the next story estimate against both the whole
// weekly ahead share and the daily pace. Limits round down to whole micro-USD.
func ReadinessAheadBudget(settings ReadinessSettings, weeklyLimitMicroUSD, weeklySpentMicroUSD, dailySpentMicroUSD int64) ReadinessBudget {
	var budget ReadinessBudget
	share := EffectiveReadinessPolicy(settings).AheadShare
	if weeklyLimitMicroUSD < 0 || weeklySpentMicroUSD < 0 || dailySpentMicroUSD < 0 || math.IsNaN(share) || math.IsInf(share, 0) || share < 0 || share > 1 {
		return budget
	}
	// The saved decimal fraction is authoritative; do not multiply money using
	// floating point and accidentally admit a story over a one-micro-USD edge.
	fraction, ok := new(big.Rat).SetString(strconv.FormatFloat(share, 'f', -1, 64))
	if !ok {
		return budget
	}
	amount := new(big.Rat).Mul(fraction, new(big.Rat).SetInt64(weeklyLimitMicroUSD))
	budget.ShareMicroUSD = new(big.Int).Quo(amount.Num(), amount.Denom()).Int64()
	// Divide before multiplying so valid large limits cannot overflow int64.
	budget.DailyPaceMicroUSD = budget.ShareMicroUSD/ReadinessWeekDays*AheadDailyPaceMultiplier + budget.ShareMicroUSD%ReadinessWeekDays*AheadDailyPaceMultiplier/ReadinessWeekDays
	budget.CanPrepare = weeklySpentMicroUSD <= budget.ShareMicroUSD-AheadStoryEstimate && dailySpentMicroUSD <= budget.DailyPaceMicroUSD-AheadStoryEstimate
	return budget
}

// ReadinessDayWindow returns the calendar day in the weekly limit's timezone;
// AddDate preserves midnight boundaries on short and long daylight-saving days.
func ReadinessDayWindow(now time.Time, zone *time.Location) (time.Time, time.Time) {
	if zone == nil {
		zone = time.UTC
	}
	local := now.In(zone)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	return start.UTC(), start.AddDate(0, 0, 1).UTC()
}
