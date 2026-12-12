// Package advertising defines disabled-by-default audio/display placement and sponsor policy.
// It does not create editorial inventory or measure commercial impressions.
package advertising

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/AntSan813/rill/internal/plans"
)

var ErrInvalidPolicy = errors.New("invalid advertising policy")

type Basis string

const (
	Unconfigured      Basis = "unconfigured"
	AudibleTime       Basis = "audible_time"
	CompletedSegments Basis = "completed_segments"
	legacyHouseCardID       = "finalfm-house-card-v1"
	maxJSONInteger    int64 = 1<<53 - 1
)

type TierPolicy struct {
	AdFree   bool   `json:"ad_free"`
	Interval *int64 `json:"interval"`
}

type Tiers struct {
	Free    TierPolicy `json:"free"`
	Creator TierPolicy `json:"creator"`
	Studio  TierPolicy `json:"studio"`
}

type Policy struct {
	Enabled bool  `json:"enabled"`
	Basis   Basis `json:"basis"`
	Tiers   Tiers `json:"tiers"`
	// TODO(next release): remove house_creative_id from the request shape.
	HouseCreativeID *string       `json:"house_creative_id"`
	Google          *GoogleConfig `json:"google,omitempty"`
}

// GoogleConfig contains publisher placements, never credentials or listener targeting.
// Account eligibility and privacy requirements remain deployment checks.
type GoogleConfig struct {
	AudioEnabled   bool   `json:"audio_enabled"`
	DisplayEnabled bool   `json:"display_enabled"`
	AudioTagURL    string `json:"audio_tag_url"`
	DisplayClient  string `json:"display_client"`
	DisplaySlot    string `json:"display_slot"`
}

func validateGoogle(g *GoogleConfig) error {
	if g == nil {
		return nil
	}
	if g.DisplayClient != "" && !regexp.MustCompile(`^ca-pub-[0-9]{16}$`).MatchString(g.DisplayClient) {
		return ErrInvalidPolicy
	}
	if g.DisplaySlot != "" && !regexp.MustCompile(`^[0-9]{1,20}$`).MatchString(g.DisplaySlot) {
		return ErrInvalidPolicy
	}
	if g.AudioTagURL != "" {
		u, err := url.Parse(g.AudioTagURL)
		if err != nil || len(g.AudioTagURL) > 4096 || u.Scheme != "https" || u.Host != "pubads.g.doubleclick.net" || u.Path != "/gampad/ads" || u.User != nil || u.Fragment != "" {
			return ErrInvalidPolicy
		}
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return ErrInvalidPolicy
		}
		if q.Get("iu") == "" || q.Get("ad_type") != "audio" || q.Get("env") != "instream" || q.Get("vpmute") != "0" || q.Get("gdfp_req") != "1" || (q.Get("output") != "vast" && q.Get("output") != "xml_vast2" && q.Get("output") != "xml_vast3" && q.Get("output") != "xml_vast4") {
			return ErrInvalidPolicy
		}
		// Only static placement and privacy parameters; no audience/content targeting.
		allowed := map[string]bool{"iu": true, "ad_type": true, "env": true, "output": true, "sz": true, "gdfp_req": true, "unviewed_position_start": true, "impl": true, "correlator": true, "vpmute": true, "plcmt": true, "npa": true, "tfcd": true, "tfua": true, "rdp": true, "gdpr": true}
		for key := range q {
			if !allowed[key] || len(q[key]) != 1 {
				return ErrInvalidPolicy
			}
		}
	}
	if g.AudioEnabled && g.AudioTagURL == "" {
		return ErrInvalidPolicy
	}
	if g.DisplayEnabled && (g.DisplayClient == "" || g.DisplaySlot == "") {
		return ErrInvalidPolicy
	}
	return nil
}

type Settings struct {
	Revision  int64     `json:"revision"`
	UpdatedAt time.Time `json:"updated_at"`
	Policy
}

func DefaultPolicy() Policy {
	return Policy{Basis: Unconfigured, Tiers: Tiers{Studio: TierPolicy{AdFree: true}}}
}

func Validate(policy Policy) error {
	invalid := func(reason string) error { return fmt.Errorf("%w: %s", ErrInvalidPolicy, reason) }
	if err := validateGoogle(policy.Google); err != nil {
		return invalid("Google placements require valid audio/display identifiers")
	}
	if policy.Tiers.Free.AdFree || policy.Tiers.Creator.AdFree || !policy.Tiers.Studio.AdFree || policy.Tiers.Studio.Interval != nil {
		return invalid("Free and Creator use recurrence; Studio stays ad-free")
	}
	if policy.HouseCreativeID != nil && *policy.HouseCreativeID != legacyHouseCardID {
		return invalid("the retired house message accepts only its legacy identifier or null")
	}
	if policy.Basis == Unconfigured {
		if policy.Enabled || policy.Tiers.Free.Interval != nil || policy.Tiers.Creator.Interval != nil {
			return invalid("choose a recurrence basis and intervals before enabling")
		}
		return nil
	}
	if policy.Basis != AudibleTime && policy.Basis != CompletedSegments {
		return invalid("choose audible editorial time or completed segments")
	}
	free, creator := policy.Tiers.Free.Interval, policy.Tiers.Creator.Interval
	if free == nil || creator == nil || *free < 1 || *creator < 1 || *free > maxJSONInteger || *creator > maxJSONInteger {
		return invalid("both recurrence intervals must be positive safe integers")
	}
	if *creator <= *free {
		return invalid("Creator's interval must exceed Free's")
	}
	return nil
}

type ListenerPolicy struct {
	Revision      int64               `json:"revision"`
	EffectiveTier *plans.Tier         `json:"effective_tier"`
	Enabled       bool                `json:"enabled"`
	Basis         Basis               `json:"basis"`
	Interval      *int64              `json:"interval"`
	AdFree        bool                `json:"ad_free"`
	SponsorSpots  []SponsorSpotPolicy `json:"sponsor_spots"`
	Google        *GoogleConfig       `json:"google,omitempty"`
}

// Resolve receives an effective server plan, not an account role or a requested
// client plan. Fixture designation never depends on an analytics cohort flag.
func Resolve(settings Settings, tier plans.Tier) (ListenerPolicy, error) {
	value := ListenerPolicy{Revision: settings.Revision, EffectiveTier: &tier, Basis: settings.Basis, AdFree: tier == plans.Studio, SponsorSpots: []SponsorSpotPolicy{}}
	if err := Validate(settings.Policy); err != nil {
		return value, err
	}
	if !plans.ValidTier(tier) {
		return value, fmt.Errorf("%w: unknown effective plan", ErrInvalidPolicy)
	}
	value.Enabled = settings.Enabled && !value.AdFree
	if !value.AdFree && settings.Google != nil {
		copy := *settings.Google
		copy.AudioEnabled = copy.AudioEnabled && value.Enabled
		value.Google = &copy
	}
	if !value.Enabled {
		return value, nil
	}
	interval := settings.Tiers.Free.Interval
	if tier == plans.Creator {
		interval = settings.Tiers.Creator.Interval
	}
	copy := *interval
	value.Interval = &copy
	return value, nil
}

// LocalPolicy preserves trusted-local playback without inferring a commercial
// plan from prototype listener or Admin headers.
func LocalPolicy(settings Settings) ListenerPolicy {
	return ListenerPolicy{Revision: settings.Revision, Basis: settings.Basis, SponsorSpots: []SponsorSpotPolicy{}}
}
