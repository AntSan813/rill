package advertising

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
)

const (
	// The owner limits a sponsor message to thirty seconds of recorded speech.
	maxSponsorSpotSeconds = 30
	// Roughly thirty seconds of speech; measured recording duration is the real gate.
	maxSponsorScriptWords = 80
	// Keep any one sponsor from dominating a listener's day.
	maxSponsorDailyCap = 10
	// A listener normally hears one sponsor at most three times per local day.
	defaultSponsorDailyCap = 3
	// Allow end-of-play timer jitter without accepting unbounded heard time.
	sponsorHeardToleranceMS = 2000
	// Bound the listener policy payload and the browser's rotation inventory.
	maxActiveSponsorSpots = 20
)

var ErrInvalidSponsorSpot = errors.New("invalid sponsor spot")

type SponsorRecording struct {
	AudioKey        string    `json:"audio_key"`
	DurationSeconds float64   `json:"duration_seconds"`
	Fingerprint     string    `json:"fingerprint"`
	RecordedAt      time.Time `json:"recorded_at"`
}

type SponsorSpot struct {
	ID        string            `json:"id"`
	Revision  int64             `json:"revision"`
	Sponsor   string            `json:"sponsor"`
	Script    string            `json:"script"`
	Voice     string            `json:"voice"`
	StartsAt  time.Time         `json:"starts_at"`
	EndsAt    *time.Time        `json:"ends_at"`
	DailyCap  int               `json:"daily_cap"`
	Enabled   bool              `json:"enabled"`
	Recording *SponsorRecording `json:"recording"`
}

type SponsorSpotPolicy struct {
	ID              string  `json:"id"`
	Sponsor         string  `json:"sponsor"`
	AudioURL        string  `json:"audio_url"`
	DurationSeconds float64 `json:"duration_seconds"`
	DailyCap        int     `json:"daily_cap"`
}

func (s SponsorSpot) Fingerprint() string {
	return domain.Hash("sponsor-spot-read-v1", s.Script, s.Voice)
}

func (s SponsorSpot) CurrentRecording() bool {
	return s.Recording != nil && s.Recording.AudioKey != "" && s.Recording.Fingerprint == s.Fingerprint() && ValidSponsorDuration(s.Recording.DurationSeconds)
}

func (s SponsorSpot) Active(at time.Time) bool {
	return s.Enabled && !at.Before(s.StartsAt) && (s.EndsAt == nil || at.Before(*s.EndsAt)) && s.CurrentRecording()
}

// NormalizeSponsorSpot is shared by saves so a current recording is always
// compared with the same trimmed script and voice representation.
func NormalizeSponsorSpot(s SponsorSpot) (SponsorSpot, error) {
	invalid := func(message string) (SponsorSpot, error) {
		return s, fmt.Errorf("%w: %s", ErrInvalidSponsorSpot, message)
	}
	s.Sponsor, s.Script, s.Voice = strings.TrimSpace(s.Sponsor), strings.TrimSpace(s.Script), strings.TrimSpace(s.Voice)
	if utf8.RuneCountInString(s.Sponsor) < 1 || utf8.RuneCountInString(s.Sponsor) > 60 {
		return invalid("Enter a sponsor name from 1 to 60 characters.")
	}
	if words := len(strings.Fields(s.Script)); words < 1 || words > maxSponsorScriptWords || utf8.RuneCountInString(s.Script) > 1000 {
		return invalid(fmt.Sprintf("Keep the script between 1 and %d words and at most 1,000 characters.", maxSponsorScriptWords))
	}
	if s.Voice == "" {
		return invalid("Choose an available voice.")
	}
	if s.StartsAt.IsZero() {
		return invalid("Choose a start date and time.")
	}
	s.StartsAt = s.StartsAt.UTC()
	if s.EndsAt != nil {
		end := s.EndsAt.UTC()
		s.EndsAt = &end
		if !end.After(s.StartsAt) {
			return invalid("The end must be after the start.")
		}
	}
	if s.DailyCap == 0 {
		s.DailyCap = defaultSponsorDailyCap
	}
	if s.DailyCap < 1 || s.DailyCap > maxSponsorDailyCap {
		return invalid(fmt.Sprintf("Choose a daily limit from 1 to %d.", maxSponsorDailyCap))
	}
	if s.Enabled && !s.CurrentRecording() {
		return invalid("Record the script before turning this spot on.")
	}
	return s, nil
}

func ValidSponsorDuration(seconds float64) bool {
	return !math.IsNaN(seconds) && seconds > 0 && seconds <= maxSponsorSpotSeconds
}

func SponsorDurationMessage(seconds float64) string {
	return fmt.Sprintf("This read runs %.1f seconds. Shorten the script to %d seconds or less.", seconds, maxSponsorSpotSeconds)
}

func SponsorHeardLimit(seconds float64) int64 {
	return int64(math.Ceil(seconds*1000)) + sponsorHeardToleranceMS
}

func ActiveSponsorLimit() int { return maxActiveSponsorSpots }

type SponsorLimits struct {
	MaxScriptWords  int `json:"max_script_words"`
	MaxDailyCap     int `json:"max_daily_cap"`
	DefaultDailyCap int `json:"default_daily_cap"`
	MaxSeconds      int `json:"max_seconds"`
}

func SponsorSpotLimits() SponsorLimits {
	return SponsorLimits{maxSponsorScriptWords, maxSponsorDailyCap, defaultSponsorDailyCap, maxSponsorSpotSeconds}
}
