package domain

import (
	"net/url"
	"regexp"
	"strings"
)

// BlueskyConfig is display metadata; the DID in Source.URL fixes identity even
// when this handle changes or is reassigned to another account.
type BlueskyConfig struct {
	Handle string `json:"handle"`
}

var blueskyDID = regexp.MustCompile(`^did:(plc:[a-z2-7]{24}|web:[a-z0-9.-]{1,253})$`)
var blueskyHandle = regexp.MustCompile(`^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
var blueskyRecordKey = regexp.MustCompile(`^[A-Za-z0-9._~:-]{1,512}$`)

func ValidBlueskyDID(value string) bool { return blueskyDID.MatchString(value) }

// AT Protocol handles are ASCII DNS labels, with an alphabetic final label.
func ValidBlueskyHandle(value string) bool {
	return len(value) <= 253 && blueskyHandle.MatchString(value)
}

func BlueskyProfileURL(did string) string { return "https://bsky.app/profile/" + did }

func BlueskyPostURL(did, rkey string) string {
	if !ValidBlueskyDID(did) || !blueskyRecordKey.MatchString(rkey) || rkey == "." || rkey == ".." {
		return ""
	}
	return BlueskyProfileURL(did) + "/post/" + rkey
}

// BlueskyDID reads a profile identity, never a handle or post address. Source
// validation additionally requires the exact canonical URL returned above.
func BlueskyDID(sourceURL string) (string, bool) {
	u, err := url.Parse(sourceURL)
	if err != nil || u.Scheme != "https" || u.Host != "bsky.app" || u.User != nil {
		return "", false
	}
	did, ok := strings.CutPrefix(u.Path, "/profile/")
	if !ok || !ValidBlueskyDID(did) {
		return "", false
	}
	return did, true
}
