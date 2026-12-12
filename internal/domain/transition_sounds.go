package domain

import "slices"

var TransitionSoundIDs = []string{"chime", "ident", "classic", "host"}

func ValidTransitionSound(sound string) bool {
	return slices.Contains(TransitionSoundIDs, sound)
}

func NormalizeTransitionStyle(style string) string {
	if style == "cue" {
		return "station"
	}
	return style
}
