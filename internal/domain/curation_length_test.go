package domain

import "testing"

func TestLongFormCurationDefaultAndBounds(t *testing.T) {
	if DefaultChannel().CurationSettings().LongFormSeconds != 420 {
		t.Fatal("stations without curation lost the seven-minute default")
	}
	policy := DefaultChannel().CurationSettings()
	for _, seconds := range []int{0, 59, 60, 420, 900, 901, -1} {
		policy.LongFormSeconds = seconds
		if policy.Valid() != (seconds == 0 || seconds >= 60 && seconds <= 900) {
			t.Fatal("incorrect long-form validation", seconds)
		}
		if seconds == 0 && (Channel{Curation: &policy}).CurationSettings().LongFormSeconds != 420 {
			t.Fatal("older saved JSON lost the default")
		}
	}
}
