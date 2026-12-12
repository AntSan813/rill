package domain

import "slices"

var PlayerStyleIDs = []string{"cover", "neon", "disc", "lines"}

func ValidPlayerStyle(style string) bool {
	return slices.Contains(PlayerStyleIDs, style)
}
