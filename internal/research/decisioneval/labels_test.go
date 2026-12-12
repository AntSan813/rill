package decisioneval

import (
	"strings"
	"testing"
)

func TestLabelsTicksUntouchedAndBreaking(t *testing.T) {
	labels, err := ParseLabels([]byte("\ufeff# Labels\r\n### S1 · Test\r\n- [X] **Worth a segment**\r\n- [ ] Skip it\r\n- [x] Breaking (play next)\r\n### S02\r\n- [ ] S02 Worth a segment\r\n- [x] S02 Skip it\r\n- [ ] S02 Breaking (play next)\r\n### S03\r\n- [ ] S03 Worth a segment\r\n- [ ] S03 Skip it\r\n- [ ] S03 Breaking (play next)\r\n- [x] P01 Same event\r\n- [ ] P01 Different\r\n* [ ] P02 Same event\r\n* [X] P02 Different\r\n- [ ] P03 Same event\r\n- [ ] P03 Different\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if labels["S01"].Worth == nil || !*labels["S01"].Worth || labels["S01"].Breaking == nil || !*labels["S01"].Breaking {
		t.Fatal("uppercase ticks or heading keys were lost")
	}
	if labels["S02"].Worth == nil || *labels["S02"].Worth || labels["S02"].Breaking == nil || *labels["S02"].Breaking {
		t.Fatal("selected skip was lost")
	}
	if labels["S03"].Worth != nil || labels["S03"].Breaking != nil || labels["P03"].SameEvent != nil {
		t.Fatal("untouched items became negative labels")
	}
	if labels["P01"].SameEvent == nil || !*labels["P01"].SameEvent || labels["P02"].SameEvent == nil || *labels["P02"].SameEvent {
		t.Fatal("pair labels changed")
	}
	labels, err = ParseLabels([]byte("- [x] S01 Worth a segment\n- [ ] S01 Breaking (play next)\n- [x] S02 Breaking (play next)"))
	if err != nil || labels["S01"].Breaking == nil || *labels["S01"].Breaking || labels["S02"].Worth != nil || labels["S02"].Breaking == nil || !*labels["S02"].Breaking {
		t.Fatal("optional breaking checkbox semantics changed", err)
	}
	labels, err = ParseLabels([]byte("```md\n- [x] S01 Skip it\n```\n- [x] S01 Worth a segment"))
	if err != nil || labels["S01"].Worth == nil || !*labels["S01"].Worth {
		t.Fatal("an example inside a code fence was scored", err)
	}
}

func TestLabelsRejectConflictingMalformedAndDuplicateTicks(t *testing.T) {
	for _, note := range []string{
		"- [x] S01 Worth a segment\n- [x] S01 Skip it",
		"- [x] S01 Skip it\n- [x] S01 Breaking (play next)",
		"- [x] P01 Same event\n- [x] P01 Different",
		"- [?] S01 Worth a segment",
		"- [?] s01 worth a segment",
		"- [x S01 Worth a segment",
		"- [x] S01 Worth a segment\n- [ ] S01 Worth a segment",
		"- [x] S01 Same event",
		"- [x] P01 Skip it",
		"- [x] Worth a segment",
		"- [x] S00 Worth a segment",
		"### S01\n- [x] Perhaps worth it",
	} {
		t.Run(strings.ReplaceAll(note, "\n", "/"), func(t *testing.T) {
			if _, err := ParseLabels([]byte(note)); err == nil {
				t.Fatal("invalid labels were accepted")
			}
		})
	}
}
