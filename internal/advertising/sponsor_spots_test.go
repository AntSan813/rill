package advertising

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestSponsorSpotValidationAndFingerprint(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	valid := SponsorSpot{Sponsor: "Fictional sponsor", Script: "A short approved sponsor message.", Voice: "fixture", StartsAt: at}
	for name, change := range map[string]func(*SponsorSpot){
		"empty sponsor":     func(s *SponsorSpot) { s.Sponsor = " " },
		"long sponsor":      func(s *SponsorSpot) { s.Sponsor = strings.Repeat("a", 61) },
		"empty script":      func(s *SponsorSpot) { s.Script = " " },
		"word ceiling":      func(s *SponsorSpot) { s.Script = strings.Repeat("word ", maxSponsorScriptWords+1) },
		"character ceiling": func(s *SponsorSpot) { s.Script = strings.Repeat("a", 1001) },
		"missing voice":     func(s *SponsorSpot) { s.Voice = "" },
		"missing start":     func(s *SponsorSpot) { s.StartsAt = time.Time{} },
		"end before start":  func(s *SponsorSpot) { end := at.Add(-time.Second); s.EndsAt = &end },
		"cap below range":   func(s *SponsorSpot) { s.DailyCap = -1 },
		"cap above range":   func(s *SponsorSpot) { s.DailyCap = maxSponsorDailyCap + 1 },
		"no recording":      func(s *SponsorSpot) { s.Enabled = true },
	} {
		t.Run(name, func(t *testing.T) {
			s := valid
			change(&s)
			if _, err := NormalizeSponsorSpot(s); !errors.Is(err, ErrInvalidSponsorSpot) {
				t.Fatal("invalid sponsor accepted", s, err)
			}
		})
	}
	s, err := NormalizeSponsorSpot(valid)
	if err != nil || s.DailyCap != defaultSponsorDailyCap || s.Fingerprint() != domain.Hash("sponsor-spot-read-v1", s.Script, s.Voice) {
		t.Fatal(s, err)
	}
	for _, duration := range []float64{-1, 0, 30.1, math.NaN(), math.Inf(1)} {
		if ValidSponsorDuration(duration) {
			t.Fatal("invalid duration", duration)
		}
	}
	if !ValidSponsorDuration(30) || SponsorHeardLimit(30) != 32000 {
		t.Fatal("duration boundary changed")
	}
}
