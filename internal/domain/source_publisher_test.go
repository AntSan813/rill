package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourcePublisherJSONIsOptionalAndBounded(t *testing.T) {
	legacy := `{"id":"source","version":1,"name":"The Verge","kind":"rss","url":"https://theverge.com/feed","categories":[],"access":"public","enabled":true}`
	var source Source
	if err := json.Unmarshal([]byte(legacy), &source); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(source)
	if err != nil || string(raw) != legacy {
		t.Fatalf("absent publisher changed existing source JSON: %s, %v", raw, err)
	}
	for _, publisher := range []string{"The Verge", strings.Repeat("x", SourceNameLimit), strings.Repeat("x", SourceNameLimit+1)} {
		data := strings.TrimSuffix(legacy, "}") + `,"publisher":"` + publisher + `"}`
		if err := json.Unmarshal([]byte(data), &source); err != nil {
			t.Fatal(err)
		}
		err := source.Validate()
		if len(publisher) > SourceNameLimit {
			if err == nil {
				t.Fatal("unbounded publisher accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal("valid optional publisher rejected", err)
		}
		raw, err := json.Marshal(source)
		var fields map[string]json.RawMessage
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["publisher"]) != `"`+publisher+`"` {
			t.Fatalf("publisher lost on JSON round trip: %s", raw)
		}
	}
}
