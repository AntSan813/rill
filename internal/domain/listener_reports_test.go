package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestSegmentRatingReasonCatalogAndPairing(t *testing.T) {
	want := map[string]string{
		"clear_explanation": "up", "relevant_story": "up", "good_depth": "up", "good_length": "up", "natural_voices": "up",
		"fact_wrong": "down", "missing_context": "down", "repetitive_stale": "down", "not_relevant": "down",
		"too_long": "down", "too_shallow": "down", "hard_to_follow": "down", "voice_pronunciation": "down", "audio_problem": "down", "other": "",
	}
	actual := SegmentRatingReasons()
	if len(actual) != len(want) {
		t.Fatalf("reason catalog has %d entries, want %d", len(actual), len(want))
	}
	seen := map[string]bool{}
	for _, reason := range actual {
		pairing, exists := want[reason.ID]
		if !exists || pairing != reason.Rating || seen[reason.ID] {
			t.Fatalf("unexpected, mispaired or duplicate reason: %+v", reason)
		}
		seen[reason.ID] = true
	}
	for reason, pairing := range want {
		for _, rating := range []string{"up", "down", "none"} {
			t.Run(reason+"/"+rating, func(t *testing.T) {
				_, err := NormalizeSegmentRating(SegmentRatingInput{Rating: rating, Reasons: []string{reason}})
				allowed := rating != "none" && (pairing == "" || pairing == rating)
				if (err == nil) != allowed {
					t.Fatalf("rating %q, reason %q: allowed=%v, err=%v", rating, reason, allowed, err)
				}
			})
		}
	}
	for _, reason := range []string{"", "CLEAR_EXPLANATION", "invented_reason"} {
		if _, err := NormalizeSegmentRating(SegmentRatingInput{Rating: "up", Reasons: []string{reason}}); err == nil {
			t.Errorf("accepted unknown reason %q", reason)
		}
	}
}

func TestSegmentRatingCanonicalReasonsAndRemoval(t *testing.T) {
	reasons := []string{"other", "good_length", "clear_explanation", "good_length"}
	before := slices.Clone(reasons)
	value, err := NormalizeSegmentRating(SegmentRatingInput{Rating: "up", Reasons: reasons, Note: "  Useful — especially the final example. \n", PlayID: "play-a", PositionMS: 1200})
	if err != nil || !slices.Equal(value.Reasons, []string{"clear_explanation", "good_length", "other"}) || value.Note != "Useful — especially the final example." || value.PlayID != "play-a" || value.PositionMS != 1200 {
		t.Fatal("rating did not normalize to one canonical payload", value, err)
	}
	if !slices.Equal(reasons, before) {
		t.Fatal("normalization mutated caller-owned reasons", reasons, before)
	}
	for _, rating := range []string{"up", "down", "none"} {
		value, err := NormalizeSegmentRating(SegmentRatingInput{Rating: rating})
		if err != nil || value.Rating != rating || value.Reasons == nil || len(value.Reasons) != 0 {
			t.Fatal("bare rating/removal was rejected or has unstable empty reasons", value, err)
		}
	}
	for _, rating := range []string{"", "UP", "removed"} {
		if _, err := NormalizeSegmentRating(SegmentRatingInput{Rating: rating}); err == nil {
			t.Errorf("accepted unsupported rating %q", rating)
		}
	}
}

func TestSegmentRatingNoteUnicodeCharacterBound(t *testing.T) {
	value, err := NormalizeSegmentRating(SegmentRatingInput{Rating: "down", Note: "  " + strings.Repeat("声", 500) + " \n"})
	if err != nil || value.Note != strings.Repeat("声", 500) {
		t.Fatal("500 Unicode characters were counted as bytes", len(value.Note), err)
	}
	if _, err := NormalizeSegmentRating(SegmentRatingInput{Rating: "down", Note: strings.Repeat("声", 501)}); err == nil {
		t.Fatal("accepted a note longer than 500 characters")
	}
}

func TestListenerReportKindCategoryAndOptionalAnchors(t *testing.T) {
	base := ListenerReportInput{RequestID: "report-1", Kind: "problem", Category: "playback", ListenerReportData: ListenerReportData{Description: "  Contact me at listener@example.com; https://example.com/?detail=own-words \n"}}
	value, err := NormalizeListenerReport(base)
	if err != nil || value.Description != "Contact me at listener@example.com; https://example.com/?detail=own-words" || value.StationID != "" || value.SegmentID != "" || value.PublicationID != "" {
		t.Fatal("general report required anchors or redacted listener-authored description", value, err)
	}
	for _, kind := range []string{"problem", "idea"} {
		for _, category := range []string{"playback", "audio", "content", "account", "other", ""} {
			t.Run(kind+"/"+category, func(t *testing.T) {
				input := base
				input.Kind, input.Category = kind, category
				_, err := NormalizeListenerReport(input)
				allowed := category != "" || kind == "idea"
				if (err == nil) != allowed {
					t.Fatalf("kind=%q category=%q allowed=%v err=%v", kind, category, allowed, err)
				}
			})
		}
	}
	for _, modify := range []func(*ListenerReportInput){
		func(v *ListenerReportInput) { v.Kind = "request" },
		func(v *ListenerReportInput) { v.Kind = "" },
		func(v *ListenerReportInput) { v.Category = "bug" },
		func(v *ListenerReportInput) { v.Description = " \n\t" },
		func(v *ListenerReportInput) { v.RequestID = "" },
		func(v *ListenerReportInput) { v.RequestID = "id with spaces" },
		func(v *ListenerReportInput) { v.RequestID = strings.Repeat("a", 81) },
	} {
		invalid := base
		modify(&invalid)
		if _, err := NormalizeListenerReport(invalid); err == nil {
			t.Errorf("accepted invalid report: %+v", invalid)
		}
	}
}

func TestListenerReportUnicodeDescriptionAndIdentityBounds(t *testing.T) {
	base := ListenerReportInput{RequestID: strings.Repeat("a", 80), Kind: "idea", ListenerReportData: ListenerReportData{Description: " \n" + strings.Repeat("é", 2000) + " \n"}}
	value, err := NormalizeListenerReport(base)
	if err != nil || value.Description != strings.Repeat("é", 2000) {
		t.Fatal("2,000-character description or 80-character request ID rejected", value, err)
	}
	base.Description = strings.Repeat("é", 2001)
	if _, err := NormalizeListenerReport(base); err == nil {
		t.Fatal("accepted a description longer than 2,000 characters")
	}
	base.Description = "Bounded report"
	base.StationID, base.SegmentID, base.PublicationID = strings.Repeat("s", 200), strings.Repeat("g", 200), strings.Repeat("p", 200)
	if _, err := NormalizeListenerReport(base); err != nil {
		t.Fatal("200-character optional identities rejected", err)
	}
	for _, modify := range []func(*ListenerReportInput){
		func(v *ListenerReportInput) { v.StationID += "s" },
		func(v *ListenerReportInput) { v.SegmentID += "g" },
		func(v *ListenerReportInput) { v.PublicationID += "p" },
	} {
		invalid := base
		modify(&invalid)
		if _, err := NormalizeListenerReport(invalid); err == nil {
			t.Errorf("accepted oversized optional identity: %+v", invalid)
		}
	}
}
