package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestV16ResolutionFlexibleAssignments(t *testing.T) {
	for _, raw := range []string{`{"policy":"one policy","targets":{"N0003":"change timeout"}}`, `{"policy":{"rule":"one policy"},"targets":{"N0003":{"change":"timeout","value":30,"preserve":"tests"}}}`, `{"policy":"one policy","targets":{"N0003":["change timeout",{"preserve":"tests"}]}}`} {
		var r Resolution
		if e := json.Unmarshal([]byte(raw), &r); e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(r.Policy, "one policy") || !strings.Contains(r.Targets["N0003"], "timeout") {
			t.Fatalf("lost policy or assignment: %+v", r)
		}
		b, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		var restored Resolution
		if e = json.Unmarshal(b, &restored); e != nil || restored.Targets["N0003"] != r.Targets["N0003"] {
			t.Fatalf("checkpoint round trip: %v", e)
		}
	}
	for _, raw := range []string{`{"policy":"x","targets":{"N0003":null}}`, `{"policy":"x","targets":{"N0003":{}}}`, `{"policy":"x","targets":{"N0003":[]}}`, `{"policy":"x","targets":{"N0003":12}}`, `{"policy":"x","targets":{"N0003":{"assignment":" "}}}`, `{"policy":"x","targets":{}}`} {
		var r Resolution
		if json.Unmarshal([]byte(raw), &r) == nil {
			t.Fatalf("accepted invalid: %s", raw)
		}
	}
}
