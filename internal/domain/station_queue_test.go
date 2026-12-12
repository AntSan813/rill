package domain

import "testing"

func TestKindTreatmentBuiltIns(t *testing.T) {
	cases := []struct {
		kind string
		want string
	}{
		{"news", "segment"},
		{"policy", "segment"},
		{"politics", "segment"},
		{"launch", "segment"},
		{"research", "segment"},
		{"funding", "segment"},
		{"customer_story", "mention"},
		{"tips", "mention"},
		{"event_coverage", "mention"},
		{"opinion", "mention"},
		{"other", "mention"},
		{"event_promotion", "skip"},
		{"unknown_kind", "mention"},
		{"", "mention"},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			for _, brief := range []ProducerBrief{{}, DefaultProducerBrief(), {Airtime: map[string]string{tc.kind: "producer"}}} {
				if got := KindTreatment(brief, tc.kind); got != tc.want {
					t.Errorf("KindTreatment(%v, %q)=%q; want %q", brief.Airtime, tc.kind, got, tc.want)
				}
			}
		})
	}
}

func TestKindTreatmentOwnerOverrides(t *testing.T) {
	for _, kind := range append(append([]string{}, StoryKinds...), "unknown_kind") {
		for _, treatment := range Treatments {
			t.Run(kind+"/"+treatment, func(t *testing.T) {
				brief := ProducerBrief{Airtime: map[string]string{kind: treatment}}
				if got := KindTreatment(brief, kind); got != treatment {
					t.Fatalf("KindTreatment(%q, %q)=%q", kind, treatment, got)
				}
				if brief.Airtime[kind] != treatment || len(brief.Airtime) != 1 {
					t.Fatal("KindTreatment mutated the owner's airtime settings")
				}
			})
		}
	}
}

func TestTreatmentPoints(t *testing.T) {
	cases := []struct {
		treatment string
		want      float64
	}{
		{"skip", 0},
		{"mention", 1},
		{"segment", 2.6},
		{"deep", 4},
		{"producer", 0},
		{"unknown_treatment", 0},
		{"", 0},
	}
	for _, tc := range cases {
		t.Run(tc.treatment, func(t *testing.T) {
			if got := TreatmentPoints(tc.treatment); got != tc.want {
				t.Errorf("TreatmentPoints(%q)=%g; want %g", tc.treatment, got, tc.want)
			}
		})
	}
}
