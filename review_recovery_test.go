package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewRecoveryActualMalformedJSONAndInvalidConflict(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprint(permanent), func(t *testing.T) {
			calls := 0
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var p struct {
					Messages []map[string]string `json:"messages"`
				}
				json.NewDecoder(r.Body).Decode(&p)
				calls++
				raw := `{"conflicts":[{"key":"","nodes":[],"reason":"bad"}]}`
				if calls == 1 {
					raw = `{"conflicts":[]}, {"conflicts":[]}`
				}
				if strings.Contains(p.Messages[0]["content"], "indexed review recovery") && !permanent {
					raw = `{"conflicts":[{"a":0,"b":1,"reason":"different timeout values"}]}`
				}
				json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": raw}})
			}))
			defer mock.Close()
			s := NewServer(filepath.Join(t.TempDir(), "state.json"))
			call := func(sys, pr string, out any, validate func() error) error {
				return s.structured(modelConfig{mock.URL, "mock", "ollama", ""}, sys, pr, out, validate, nil)
			}
			batch := map[string][]Claim{"N0003": {{"timeout", "30", "30 seconds"}}, "N0007": {{"timeout", "5", "5 seconds"}}}
			cs, e := reviewContractBatch(call, "interface compatibility adversary", "game", batch)
			if permanent {
				if e == nil || calls != 6 {
					t.Fatalf("failure incorrectly passed: %v %d", e, calls)
				}
				return
			}
			if e != nil || len(cs) != 1 || strings.Join(cs[0].Nodes, ",") != "N0003,N0007" || calls != 4 {
				t.Fatalf("%+v %v calls=%d", cs, e, calls)
			}
		})
	}
}
func TestReviewRecoverySmallerWindowsCoverEveryPair(t *testing.T) {
	batch := map[string][]Claim{}
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("n%d", i)
		batch[id] = []Claim{{"key" + id, "v", id}}
	}
	pairs := map[string]bool{}
	call := func(sys, pr string, out any, validate func() error) error {
		if !strings.Contains(sys, "indexed review recovery") {
			return validationExhausted{fmt.Errorf("invalid conflict")}
		}
		var facts []indexedFact
		if e := json.Unmarshal([]byte(strings.SplitN(pr, "\nClaims: ", 2)[1]), &facts); e != nil {
			t.Fatal(e)
		}
		if len(facts) > 2 {
			return validationExhausted{fmt.Errorf("window too difficult")}
		}
		reply := `{"conflicts":[]}`
		for i, a := range facts {
			for _, b := range facts[i+1:] {
				pairs[a.Node+"/"+b.Node] = true
				if a.Node == "n0" && b.Node == "n5" {
					reply = `{"conflicts":[{"a":0,"b":1,"reason":"distant incompatible claims"}]}`
				}
			}
		}
		if e := json.Unmarshal([]byte(reply), out); e != nil {
			return e
		}
		return validate()
	}
	cs, e := reviewContractBatch(call, "reviewer", "game", batch)
	if e != nil || len(pairs) != 15 || len(cs) != 1 {
		t.Fatalf("coverage=%d conflicts=%+v err=%v", len(pairs), cs, e)
	}
}
