package feeds

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func TestRobotsLargestPolicyHeapBound(t *testing.T) {
	var many strings.Builder
	many.WriteString("User-agent: *\n")
	for index := range RobotsRuleLimit {
		fmt.Fprintf(&many, "Disallow: /%04d%s\n", index, strings.Repeat("x", RobotsRuleBytesLimit/RobotsRuleLimit-5))
	}
	// Cross the builder's 64-byte growth boundary while still using the full
	// normalized-byte allowance; retaining its spare capacity exceeds budget.
	var unaligned strings.Builder
	unaligned.WriteString("User-agent: *\n")
	const ruleLength = 65
	for index := range RobotsRuleBytesLimit / ruleLength {
		fmt.Fprintf(&unaligned, "Disallow: /%04d%s\n", index, strings.Repeat("x", ruleLength-5))
	}
	fmt.Fprintf(&unaligned, "Disallow: /%s\n", strings.Repeat("z", RobotsRuleBytesLimit%ruleLength-1))
	for _, fixture := range []struct {
		name, body string
		rules      int
	}{
		{"one-long-literal", "User-agent: *\nDisallow: /" + strings.Repeat("a", RobotsRuleBytesLimit-1), 1},
		{"maximum-distinct-rules", many.String(), RobotsRuleLimit},
		{"unaligned-distinct-rules", unaligned.String(), RobotsRuleBytesLimit/ruleLength + 1},
		{"many-wildcards", "User-agent: *\nDisallow: /" + strings.Repeat("a*", (RobotsRuleBytesLimit-2)/2) + "a", 1},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			// Average several independent policies to reduce runtime bookkeeping
			// noise without retaining a full cache of the old compiled regexps.
			const samples = 8
			const cacheHeapBudget = 16 << 20
			var policies [samples]robotsPolicy
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			for index := range policies {
				policies[index] = parseRobots([]byte(fixture.body))
				if policies[index].unavailable || len(policies[index].rules) != fixture.rules {
					t.Fatalf("largest policy rejected: unavailable=%v rules=%d want=%d", policies[index].unavailable, len(policies[index].rules), fixture.rules)
				}
			}
			runtime.GC()
			runtime.ReadMemStats(&after)
			retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
			runtime.KeepAlive(policies)
			runtime.KeepAlive(fixture.body)
			perPolicy := retained / samples
			cacheHeap := perPolicy * RobotsOriginLimit
			t.Logf("retained heap: %d bytes/policy; %d bytes at %d origins", perPolicy, cacheHeap, RobotsOriginLimit)
			if cacheHeap > cacheHeapBudget {
				t.Fatalf("retained policy heap %d exceeds combined cache budget %d", cacheHeap, cacheHeapBudget)
			}
		})
	}
}
