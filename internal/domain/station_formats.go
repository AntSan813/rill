package domain

const (
	FormatDiscussion = "two_host"
	// FormatExplainer retains the stored solo_reporter ID used by frozen requests.
	FormatExplainer = "solo_reporter"
	FormatSolo      = FormatExplainer
	FormatCritique  = "host_critique"
	FormatQuickTake = "quick_take"
)

// Narrator uses the saved choice when it belongs to the cast. An omitted or
// stale choice retains the station's first host as the one-voice narrator.
func (channel Channel) Narrator() Host {
	narratorID := channel.CurationSettings().NarratorHostID
	for _, host := range channel.Hosts {
		if host.ID == narratorID {
			return host
		}
	}
	if len(channel.Hosts) > 0 {
		return channel.Hosts[0]
	}
	return Host{}
}

// Legacy stations retain their two-host format. An explicit empty selection is
// invalid; the omitted selection means the original format.
func (policy CurationSettings) ValidPresentation() bool {
	if policy.PreferredDepth != "" && policy.PreferredDepth != "auto" && policy.PreferredDepth != "brief" && policy.PreferredDepth != "standard" && policy.PreferredDepth != "deep" {
		return false
	}
	if policy.AllowedFormats != nil && len(policy.AllowedFormats) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, format := range policy.AllowedFormats {
		if seen[format] || format != FormatDiscussion && format != FormatExplainer && format != FormatCritique && format != FormatQuickTake {
			return false
		}
		seen[format] = true
	}
	return true
}

// ValidPresentationForWrite shares reader validation: every supported format is
// understood by the read-compatible rollback release.
func (policy CurationSettings) ValidPresentationForWrite() bool {
	return policy.ValidPresentation()
}

func (policy CurationSettings) NormalizedPresentation() CurationSettings {
	if policy.PreferredDepth == "" {
		policy.PreferredDepth = "auto"
	}
	if policy.AllowedFormats == nil {
		policy.AllowedFormats = []string{FormatDiscussion}
	} else {
		policy.AllowedFormats = append([]string{}, policy.AllowedFormats...)
	}
	return policy
}
