package store

import (
	"fmt"
	"sort"
)

// Each page repeats the hubs needed to follow complete story paths. The
// offset counts bundles rather than slicing the five independently sized lanes.
func lineagePage(nodes map[string]LineageNode, edges []LineageEdge, f LineageFilter) ([]LineageNode, []LineageEdge, *int, int) {
	incoming, outgoing := map[string][]LineageEdge{}, map[string][]LineageEdge{}
	for _, e := range edges {
		incoming[e.To] = append(incoming[e.To], e)
		outgoing[e.From] = append(outgoing[e.From], e)
	}
	less := func(a, b string) bool {
		left, right := nodes[a], nodes[b]
		if !left.At.Equal(right.At) {
			return left.At.After(right.At)
		}
		return a < b
	}
	sorted := func(keys []string) []string {
		sort.Slice(keys, func(i, j int) bool { return less(keys[i], keys[j]) })
		return keys
	}
	storyKeys := []string{}
	for key, n := range nodes {
		if n.Kind == "story" {
			storyKeys = append(storyKeys, key)
		}
	}
	sorted(storyKeys)
	bundles := []map[string]bool{}
	covered := map[string]bool{}
	addAncestors := func(bundle map[string]bool, article string) {
		bundle[article] = true
		for _, e := range incoming[article] {
			if nodes[e.From].Kind == "source" {
				bundle[e.From] = true
			}
		}
	}
	addDescendants := func(bundle map[string]bool, segment string) {
		bundle[segment] = true
		for _, e := range outgoing[segment] {
			if nodes[e.To].Kind == "station" {
				bundle[e.To] = true
			}
		}
	}
	for _, story := range storyKeys {
		articles, segments := []string{}, []string{}
		for _, e := range incoming[story] {
			if nodes[e.From].Kind == "article" {
				articles = append(articles, e.From)
			}
		}
		for _, e := range outgoing[story] {
			if nodes[e.To].Kind == "segment" {
				segments = append(segments, e.To)
			}
		}
		sorted(articles)
		sorted(segments)
		// A long history is split at story boundaries with the same root repeated;
		// every article/segment remains individually reachable on an expanded page.
		articleChunks := max(1, (len(articles)+39)/40)
		segmentChunks := max(1, (len(segments)+39)/40)
		for part := 0; part < max(articleChunks, segmentChunks); part++ {
			bundle := map[string]bool{story: true}
			a := min((part%articleChunks)*40, len(articles))
			z := min(a+40, len(articles))
			for _, key := range articles[a:z] {
				addAncestors(bundle, key)
			}
			a = min((part%segmentChunks)*40, len(segments))
			z = min(a+40, len(segments))
			for _, key := range segments[a:z] {
				addDescendants(bundle, key)
			}
			bundles = append(bundles, bundle)
			for key := range bundle {
				covered[key] = true
			}
		}
	}
	remaining := []string{}
	for key := range nodes {
		if !covered[key] {
			remaining = append(remaining, key)
		}
	}
	sorted(remaining)
	for _, key := range remaining {
		if covered[key] {
			continue
		}
		bundle := map[string]bool{}
		switch nodes[key].Kind {
		case "article":
			addAncestors(bundle, key)
		case "segment":
			addDescendants(bundle, key)
		default:
			bundle[key] = true
		}
		bundles = append(bundles, bundle)
		for key := range bundle {
			covered[key] = true
		}
	}
	page := map[string]LineageNode{}
	offset := min(f.Offset, len(bundles))
	nextIndex := offset
	for nextIndex < len(bundles) {
		bundle := bundles[nextIndex]
		extra := 0
		for key := range bundle {
			if _, ok := page[key]; !ok {
				extra++
			}
		}
		if len(page) > 0 && len(page)+extra > PipelineLineageLimit-1 {
			break
		}
		for key := range bundle {
			page[key] = nodes[key]
		}
		nextIndex++
		if len(page) >= PipelineLineageLimit-1 {
			break
		}
	}
	pageEdges := []LineageEdge{}
	for _, e := range edges {
		if _, ok := page[e.From]; !ok {
			continue
		}
		if _, ok := page[e.To]; ok {
			pageEdges = append(pageEdges, e)
		}
	}
	hidden := 0
	// Hundreds of independent connectors or stations supporting one item are
	// represented as groups while retaining their actual relationship edges.
	// Typical large histories use the complete small bundles above.
	if len(page) > PipelineLineageLimit-1 {
		for _, kind := range []string{"source", "station", "article", "segment"} {
			keys := []string{}
			for key, n := range page {
				if n.Kind == kind {
					keys = append(keys, key)
				}
			}
			if len(keys) < 80 {
				continue
			}
			sorted(keys)
			keys = keys[40:]
			group := LineageNode{ID: fmt.Sprintf("group-%s-%d", kind, offset), Kind: kind, Label: fmt.Sprintf("%d %ss", len(keys), kind), Status: "waiting", Counts: map[string]int{"total": len(keys)}, Collapsed: true}
			group.Reason = "Choose a source or station filter to inspect these connections."
			groupKey := lineageKey(group)
			replace := map[string]bool{}
			for _, key := range keys {
				delete(page, key)
				replace[key] = true
			}
			page[groupKey] = group
			for i, e := range pageEdges {
				if replace[e.From] {
					pageEdges[i].From = groupKey
				}
				if replace[e.To] {
					pageEdges[i].To = groupKey
				}
			}
			if len(page) <= PipelineLineageLimit-1 {
				break
			}
		}
	}
	var next *int
	if nextIndex < len(bundles) {
		next = &nextIndex
		query := f
		query.Offset = nextIndex
		group := LineageNode{ID: fmt.Sprintf("group-page-%d", nextIndex), Kind: "article", Label: fmt.Sprintf("%d more groups", len(bundles)-nextIndex), Status: "waiting", Counts: map[string]int{"total": len(bundles) - nextIndex}, Collapsed: true, Expand: &query}
		page[lineageKey(group)] = group
	}
	hidden = 0
	for key := range nodes {
		if _, ok := page[key]; !ok {
			hidden++
		}
	}
	values := make([]LineageNode, 0, len(page))
	for _, n := range page {
		values = append(values, n)
	}
	order := map[string]int{"source": 0, "article": 1, "story": 2, "segment": 3, "station": 4}
	sort.Slice(values, func(i, j int) bool {
		a, b := values[i], values[j]
		if order[a.Kind] != order[b.Kind] {
			return order[a.Kind] < order[b.Kind]
		}
		return less(lineageKey(a), lineageKey(b))
	})
	return values, pageEdges, next, hidden
}
