package feeds

import "testing"

func TestRobotsMatch(t *testing.T) {
	for _, fixture := range []struct {
		name, pattern, path string
		match               bool
	}{
		{"empty-pattern-empty-path", "", "", true},
		{"empty-pattern-prefix", "", "/news", true},
		{"literal-prefix", "/news", "/news/story", true},
		{"literal-exact", "/news", "/news", true},
		{"literal-missing", "/news", "/other", false},
		{"prefix-is-anchored", "/news", "/other/news", false},
		{"literal-longer-than-path", "/news", "/new", false},
		{"star-empty", "*", "", true},
		{"star-anything", "*", "/news/story", true},
		{"star-at-start", "*news", "/latest/news/story", true},
		{"star-at-start-missing", "*news", "/latest/story", false},
		{"star-at-end-empty", "/news*", "/news", true},
		{"star-at-end", "/news*", "/news/story", true},
		{"stars-at-both-ends", "*news*", "/latest/news/story", true},
		{"multiple-stars-empty", "***", "", true},
		{"multiple-stars", "/a**b***c", "/a/one/b/two/c/end", true},
		{"multiple-stars-zero-width", "/a**b***c", "/abc", true},
		{"multiple-stars-order", "/a*b*c", "/acb", false},
		{"missing-middle-segment", "/a*b*c", "/ac", false},
		{"greedy-early-middle", "/a*b*c$", "/ab/b/c", true},
		{"anchor-only-empty", "$", "", true},
		{"anchor-only-nonempty", "$", "/", false},
		{"anchored-literal", "/news$", "/news", true},
		{"anchored-literal-extra", "/news$", "/news/story", false},
		{"anchored-literal-query", "/news$", "/news?latest=1", false},
		{"anchored-star-empty", "*$", "", true},
		{"anchored-star", "*$", "/anything", true},
		{"anchored-trailing-star", "/news*$", "/news/story", true},
		{"anchored-suffix", "*.atom$", "/news.atom", true},
		{"anchored-suffix-repeated", "*.atom$", "/first.atom/last.atom", true},
		{"anchored-suffix-extra", "*.atom$", "/news.atom/other", false},
		{"anchored-multiple-segments", "/a*b*c$", "/ab/c/c", true},
		{"anchored-segments-cannot-overlap", "/a*b*bc$", "/abc", false},
		{"anchored-suffix-too-long", "/a*ab$", "/ab", false},
		{"internal-dollar-is-literal", "/price$tag", "/price$tag/story", true},
		{"regex-punctuation-is-literal", "/file.[x]+?$", "/file.[x]+?", true},
		{"regex-punctuation-mismatch", "/file.[x]+?$", "/file.axxx", false},
		{"encoded-star-is-literal", "/a%2Ab$", "/a%2Ab", true},
		{"encoded-star-is-not-wildcard", "/a%2Ab$", "/axxxb", false},
		{"encoded-dollar-is-literal", "/end%24", "/end%24/story", true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			if got := robotsMatch(fixture.pattern, fixture.path); got != fixture.match {
				t.Fatalf("robotsMatch(%q, %q)=%v want=%v", fixture.pattern, fixture.path, got, fixture.match)
			}
		})
	}
}
