package domain

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	// WebsiteLinkPatternLimit keeps user-supplied patterns small and reviewable.
	WebsiteLinkPatternLimit = 200
	// WebsiteLinkPatternMinSegments requires a path selection rather than the site root.
	WebsiteLinkPatternMinSegments = 1
	// WebsiteLinkPatternSegments bounds matching work while covering ordinary article paths.
	WebsiteLinkPatternSegments = 8
)

// WebsiteConfig is optional acquisition configuration only for Website sources.
// An empty pattern detects a repeated group of article links on each poll.
type WebsiteConfig struct {
	LinkPattern string `json:"link_pattern"`
}

var websitePatternSegment = regexp.MustCompile(`^(?:\*|[A-Za-z0-9._~%-]+)$`)

func ValidateWebsiteLinkPattern(pattern string) error {
	if pattern == "" {
		return nil
	}
	if len(pattern) > WebsiteLinkPatternLimit || !strings.HasPrefix(pattern, "/") {
		return fmt.Errorf("article link pattern must start with / and use at most %d characters", WebsiteLinkPatternLimit)
	}
	segments := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	if len(segments) > WebsiteLinkPatternSegments {
		return fmt.Errorf("article link pattern must have %d–%d path segments", WebsiteLinkPatternMinSegments, WebsiteLinkPatternSegments)
	}
	for _, segment := range segments {
		if !websitePatternSegment.MatchString(segment) {
			return fmt.Errorf("article link pattern segments must be a literal path or * for one segment")
		}
	}
	return nil
}
