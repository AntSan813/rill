// Package plans resolves product capabilities independently from account roles
// and resource authorization. Resolution is pure and receives its clock input.
package plans

import (
	"fmt"
	"time"
)

type Tier string

const (
	Free    Tier = "free"
	Creator Tier = "creator"
	Studio  Tier = "studio"
)

func ValidTier(tier Tier) bool { return rank(tier) >= 0 }

func rank(tier Tier) int {
	switch tier {
	case Free:
		return 0
	case Creator:
		return 1
	case Studio:
		return 2
	default:
		return -1
	}
}

type Grant struct {
	ID        string     `json:"id"`
	Tier      Tier       `json:"tier"`
	StartsAt  time.Time  `json:"starts_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

type Capabilities struct {
	Listen          bool `json:"listen"`
	ReadStories     bool `json:"read_stories"`
	CreateStations  bool `json:"create_stations"`
	PrivateStations bool `json:"private_stations"`
	CreateSources   bool `json:"create_sources"`
	WriteScripts    bool `json:"write_scripts"`
	PublishScripts  bool `json:"publish_scripts"`
	HostControls    bool `json:"host_controls"`
	OwnerAnalytics  bool `json:"owner_analytics"`
	NewProduction   bool `json:"new_production"`
	AdFree          bool `json:"ad_free"`
}

type Access struct {
	BaseTier      Tier         `json:"base_tier"`
	EffectiveTier Tier         `json:"effective_tier"`
	Grant         *Grant       `json:"grant,omitempty"`
	GrantActive   bool         `json:"grant_active"`
	Capabilities  Capabilities `json:"capabilities"`
}

// Resolve chooses the higher of the base and one currently valid grant. Grant
// start is inclusive and expiry exclusive; grants never stack allowances. An
// invalid stored tier or malformed grant fails closed with no capabilities.
func Resolve(base Tier, grant *Grant, now time.Time) (Access, error) {
	access := Access{BaseTier: base, Grant: grant}
	if !ValidTier(base) {
		return access, fmt.Errorf("unknown base plan")
	}
	if grant != nil && (!ValidTier(grant.Tier) || grant.StartsAt.IsZero() || !grant.ExpiresAt.After(grant.StartsAt)) {
		return access, fmt.Errorf("invalid complimentary plan grant")
	}
	access.EffectiveTier = base
	if grant != nil && grant.RevokedAt == nil && !now.Before(grant.StartsAt) && now.Before(grant.ExpiresAt) {
		access.GrantActive = true
		if rank(grant.Tier) > rank(base) {
			access.EffectiveTier = grant.Tier
		}
	}
	creator := rank(access.EffectiveTier) >= rank(Creator)
	access.Capabilities = Capabilities{
		Listen: true, ReadStories: true,
		CreateStations: creator, PrivateStations: creator, CreateSources: creator,
		WriteScripts: creator, PublishScripts: creator, HostControls: creator,
		OwnerAnalytics: creator, NewProduction: creator, AdFree: access.EffectiveTier == Studio,
	}
	return access, nil
}

type Capability string

const (
	Listen          Capability = "listen"
	ReadStories     Capability = "read_stories"
	CreateStations  Capability = "create_stations"
	PrivateStations Capability = "private_stations"
	CreateSources   Capability = "create_sources"
	WriteScripts    Capability = "write_scripts"
	PublishScripts  Capability = "publish_scripts"
	HostControls    Capability = "host_controls"
	OwnerAnalytics  Capability = "owner_analytics"
	NewProduction   Capability = "new_production"
	AdFree          Capability = "ad_free"
)

func (access Access) Allows(capability Capability) bool {
	if !ValidTier(access.BaseTier) || !ValidTier(access.EffectiveTier) {
		return false
	}
	values := access.Capabilities
	switch capability {
	case Listen:
		return values.Listen
	case ReadStories:
		return values.ReadStories
	case CreateStations:
		return values.CreateStations
	case PrivateStations:
		return values.PrivateStations
	case CreateSources:
		return values.CreateSources
	case WriteScripts:
		return values.WriteScripts
	case PublishScripts:
		return values.PublishScripts
	case HostControls:
		return values.HostControls
	case OwnerAnalytics:
		return values.OwnerAnalytics
	case NewProduction:
		return values.NewProduction
	case AdFree:
		return values.AdFree
	default:
		return false
	}
}

func RequiredTier(capability Capability) Tier {
	switch capability {
	case Listen, ReadStories:
		return Free
	case AdFree:
		return Studio
	default:
		return Creator
	}
}

func Message(capability Capability) string {
	action := "use this feature"
	switch capability {
	case CreateStations:
		action = "create a station"
	case PrivateStations:
		action = "create a private station"
	case CreateSources:
		action = "manage RSS sources and acquisition"
	case WriteScripts:
		action = "write or edit scripts"
	case PublishScripts:
		action = "publish a script"
	case HostControls:
		action = "change or audition hosts"
	case OwnerAnalytics:
		action = "view owner analytics"
	case NewProduction:
		action = "prepare new owner production"
	case AdFree:
		return "Studio access is required for ad-free listening."
	}
	return "Creator or Studio access is required to " + action + ". Your saved work remains available."
}
