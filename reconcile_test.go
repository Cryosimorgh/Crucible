package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportRegression(t *testing.T) {
	b, e := os.ReadFile("testdata/tictactoe-v06.json")
	if e != nil {
		t.Fatal(e)
	}
	var x struct {
		Nodes []Node `json:"nodes"`
	}
	if e = json.Unmarshal(b, &x); e != nil {
		t.Fatal(e)
	}
	// Human-labelled extraction fixture from the actual export, not an LLM benchmark.
	cases := []struct{ id, k, v, q string }{
		{"N0002", "board.cell.internal_base", "0", "Cell = int (0-8)"}, {"N0007", "board.cell.internal_base", "1", "Cell = int (range 1-9"},
		{"N0002", "board.move.method", "place", "board.place(cell: Cell, marker: Marker)"}, {"N0004", "board.move.method", "apply_move", "Board.apply_move()"},
		{"N0002", "board.serialization.method", "to_string", "board.to_string()"}, {"N0003", "board.serialization.method", "to_prompt_string", "board.to_prompt_string()"},
		{"N0003", "ai.attempts.total", "3", "up to 3 attempts total"}, {"N0009", "ai.attempts.total", "4", "1 initial + 3 retries"},
		{"N0004", "player.get_move.signature", "board, marker -> Cell", "async def get_move(board: Board, marker: Marker) -> Cell"}, {"N0007", "player.get_move.signature", "state -> MoveResult", "async def get_move(state: BoardState) -> MoveResult"},
	}
	claims := map[string][]Claim{}
	for _, c := range cases {
		found := false
		for _, n := range x.Nodes {
			if n.ID == c.id && strings.Contains(specText(n), c.q) {
				found = true
			}
		}
		if !found {
			t.Fatalf("quote missing: %+v", c)
		}
		claims[c.id] = append(claims[c.id], Claim{c.k, c.v, c.q})
	}
	if len(claimConflicts(claims)) != 5 {
		t.Fatal(claimConflicts(claims))
	}
}
func TestReconcileRepairAndGate(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		sys, pr := p.Messages[0]["content"], p.Messages[1]["content"]
		out := `{"conflicts":[]}`
		switch {
		case strings.Contains(sys, "Contract extractor"):
			v := "0"
			if strings.Contains(pr, "base=1") {
				v = "1"
			}
			out = `{"claims":[{"key":"cell.base","value":"` + v + `","quote":"base=` + v + `"}]}`
		case strings.Contains(sys, "Coordinated contract resolution architect"):
			out = `{"policy":"base=0 for all nodes","targets":{"a":"retain base=0","b":"change base=1 to base=0"}}`
		case strings.Contains(sys, "Bounded contract repair engineer"):
			out = `{"edits":[]}`
			if strings.Contains(strings.SplitN(pr, "SOURCE:\n", 2)[1], "base=1") {
				out = `{"edits":[{"old":"base=1","new":"base=0"}]}`
			}
		case strings.Contains(sys, "coordinated transaction issue adversary"):
			out = `{"checks":[{"index":0,"status":"resolved","reason":"both now declare base=0"}]}`
		case strings.Contains(sys, "preservation adversary"):
			out = `{"accept":true,"reason":"tests retained"}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": out}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Running = true
	s.st.Nodes = []Node{{ID: "a", Kind: "branch", Status: "complete", Reviewed: true, Description: "base=0", Findings: []string{"test A"}}, {ID: "b", Kind: "branch", Status: "complete", Reviewed: true, Description: "base=1", Findings: []string{"test B"}}}
	for i := 0; i < 100 && s.step(); i++ {
	}
	if !s.st.Reconciliation.Passed || s.st.Reconciliation.Round != 1 || len(s.st.Reconciliation.History) != 1 {
		t.Fatalf("%+v %s", s.st.Reconciliation, s.st.Error)
	}
	w := httptest.NewRecorder()
	s.handoffV7(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), `"contract_checks_passed":true`) {
		t.Fatal(w.Body.String())
	}
	s.st.Nodes[0].Description = "changed"
	w = httptest.NewRecorder()
	s.handoffV7(w, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(w.Body.String(), `"contract_checks_passed":false`) {
		t.Fatal(w.Body.String())
	}
}
func TestReconcileRejectsFabricatedEvidence(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"claims":[{"key":"x","value":"1","quote":"fabricated"}]}`}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Nodes = []Node{{ID: "a", Kind: "branch", Status: "complete", Reviewed: true, Description: "actual"}}
	if s.step() || s.st.Reconciliation.Passed || !strings.Contains(s.st.Error, "ungrounded") {
		t.Fatal(s.st)
	}
}

func TestReconcileCorrectsUngroundedClaim(t *testing.T) {
	calls := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		out := `{"claims":[{"key":"base","value":"0","quote":"fabricated"}]}`
		if calls > 1 {
			out = `{"claims":[{"key":"base","value":"0","quote":"base=0"}]}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": out}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Running = true
	s.st.Nodes = []Node{{ID: "a", Kind: "branch", Status: "complete", Reviewed: true, Description: "base=0"}}
	if !s.step() || calls != 2 || len(s.st.Reconciliation.Claims["a"]) != 1 || s.st.Error != "" {
		t.Fatalf("calls=%d error=%s claims=%+v", calls, s.st.Error, s.st.Reconciliation.Claims)
	}
}

func TestRethinkNodeAfterRepeatedWrongSource(t *testing.T) {
	for _, recoverOK := range []bool{true, false} {
		t.Run(map[bool]string{true: "recover", false: "exhaust"}[recoverOK], func(t *testing.T) {
			extracts, rethinks, reviews := 0, 0, 0
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var p struct {
					Messages []map[string]string `json:"messages"`
				}
				json.NewDecoder(r.Body).Decode(&p)
				sys, pr := p.Messages[0]["content"], p.Messages[1]["content"]
				out := ""
				switch {
				case strings.Contains(sys, "Contract extractor"):
					extracts++
					if strings.Contains(pr, "SOURCE:\n") && strings.Contains(pr, "explicit protocol=HTTP") && recoverOK {
						out = `{"claims":[{"key":"adapter.protocol","value":"HTTP","quote":"explicit protocol=HTTP"}]}`
					} else {
						out = `{"claims":[{"key":"adapter.protocol.openai_compatible","value":"true","quote":"the ability for an openAI compatible local ai to connect to it"}]}`
					}
				case strings.Contains(sys, "Targeted node rethink"):
					rethinks++
					out = `{"description":"explicit protocol=HTTP","findings":["test retained"]}`
				case strings.Contains(sys, "preservation adversary"):
					reviews++
					out = `{"accept":true,"reason":"test retained"}`
				}
				json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": out}})
			}))
			defer mock.Close()
			path := filepath.Join(t.TempDir(), "state.json")
			s := NewServer(path)
			s.st.Endpoint = mock.URL
			s.st.Model = "mock"
			s.st.Running = true
			s.st.Topic = "the ability for an openAI compatible local ai to connect to it"
			s.st.Nodes = []Node{{ID: "N0001", Kind: "branch", Status: "complete", Reviewed: true, Description: "root contract"}, {ID: "N0007", Kind: "branch", Status: "complete", Reviewed: true, Description: "original protocol", Findings: []string{"test retained"}}}
			s.st.Reconciliation = Reconciliation{Digest: specDigest(s.st.Nodes), Claims: map[string][]Claim{"N0001": {{"root", "contract", "root contract"}}}}
			ok := s.step()
			saved := NewServer(path)
			if ok != recoverOK || len(saved.st.Reconciliation.Claims["N0001"]) != 1 || saved.st.Nodes[0].Description != "root contract" {
				t.Fatalf("ok=%v state=%+v", ok, saved.st)
			}
			if recoverOK {
				if extracts != 4 || rethinks != 1 || reviews != 1 || saved.st.Nodes[1].Description != "explicit protocol=HTTP" || len(saved.st.Reconciliation.History) != 1 || len(saved.st.Reconciliation.Claims["N0007"]) != 1 || saved.st.Error != "" {
					t.Fatalf("calls=%d,%d,%d state=%+v", extracts, rethinks, reviews, saved.st)
				}
			} else {
				if extracts != 9 || rethinks != 2 || reviews != 2 || saved.st.Nodes[1].Description != "original protocol" || len(saved.st.Reconciliation.History) != 0 || !strings.Contains(saved.st.Error, "recovery failed after 2") || saved.st.Reconciliation.Passed {
					t.Fatalf("calls=%d,%d,%d state=%+v", extracts, rethinks, reviews, saved.st)
				}
			}
		})
	}
}

func TestOversizedContractMatrixCheckpointAndCrossBatchConflict(t *testing.T) {
	for _, conflicting := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "cross-batch conflict"}[conflicting], func(t *testing.T) {
			t.Setenv("CRUCIBLE_REVIEW_BYTES", "12000")
			calls := 0
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var p struct {
					Messages []map[string]string `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
					t.Error(err)
					return
				}
				pr := p.Messages[1]["content"]
				calls++
				pos := strings.LastIndex(pr, "\n")
				if pos < 0 {
					t.Error("missing matrix")
					return
				}
				var batch map[string][]Claim
				if err := json.Unmarshal([]byte(pr[pos+1:]), &batch); err != nil {
					t.Error(err)
					return
				}
				if len(pr[pos+1:]) > 12000 {
					t.Error("oversized review")
				}
				out := `{"conflicts":[]}`
				if _, ok := batch["a"]; ok {
					if _, ok := batch["h"]; ok && conflicting {
						out = `{"conflicts":[{"key":"different.aliases","nodes":["a","h"],"reason":"incompatible interfaces across partitions"}]}`
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": out}})
			}))
			defer mock.Close()
			path := filepath.Join(t.TempDir(), "state.json")
			s := NewServer(path)
			s.st.Endpoint = mock.URL
			s.st.Model = "mock"
			s.st.Running = true
			claims := map[string][]Claim{}
			for i := 0; i < 8; i++ {
				id := string(rune('a' + i))
				quote := strings.Repeat(id, 4100)
				s.st.Nodes = append(s.st.Nodes, Node{ID: id, Kind: "branch", Status: "complete", Reviewed: true, Description: quote})
				claims[id] = []Claim{{"key." + id, "value", quote}}
			}
			packed, _ := json.Marshal(claims)
			if len(packed) <= 30000 {
				t.Fatal("fixture too small")
			}
			s.st.Reconciliation = Reconciliation{Digest: specDigest(s.st.Nodes), Claims: claims, Round: 2}
			if !s.step() || calls != 1 {
				t.Fatalf("first batch not checkpointed: %d %s", calls, s.st.Error)
			}
			s = NewServer(path)
			if len(s.st.Reconciliation.Reviews) != 1 {
				t.Fatal("review lost on restart")
			}
			for i := 0; i < 100 && len(s.st.Reconciliation.Reviews) < 72 && s.step(); i++ {
			}
			if !conflicting {
				s.step()
			}
			a := s.st.Reconciliation
			if calls != 72 || len(a.Reviews) != 72 || a.ReviewTotal != 72 {
				t.Fatalf("coverage %d %d %d", calls, len(a.Reviews), a.ReviewTotal)
			}
			if a.Passed == conflicting {
				t.Fatalf("unexpected verdict %v, %s", a.Passed, s.st.Error)
			}
			if conflicting {
				found := false
				for _, cs := range a.Reviews {
					for _, c := range cs {
						if c.Key == "different.aliases" {
							found = true
						}
					}
				}
				if !found || a.Passed {
					t.Fatalf("cross-batch conflict lost: %+v", a.Reviews)
				}
			}
		})
	}
}

func TestPartitionPreservesClaimsWithinOneNode(t *testing.T) {
	claims := map[string][]Claim{"a": {}, "empty": nil}
	for i := 0; i < 15; i++ {
		claims["a"] = append(claims["a"], Claim{string(rune('a' + i)), "value", strings.Repeat("x", 1000)})
	}
	blocks, err := contractBlocks(claims, 6000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	empty := false
	for i, b := range blocks {
		if _, ok := b["empty"]; ok {
			empty = true
		}
		for _, c := range b["a"] {
			if seen[c.Key] {
				t.Fatal("duplicate claim")
			}
			seen[c.Key] = true
		}
		for j := i; j < len(blocks); j++ {
			batch := b
			if i != j {
				batch = combineBlocks(b, blocks[j])
			}
			raw, _ := json.Marshal(batch)
			if len(raw) > 6000 {
				t.Fatal("budget exceeded")
			}
		}
	}
	if len(seen) != 15 || !empty {
		t.Fatal("lost claims or empty node")
	}
}

func TestReconciliationDecisionApprovalAndRepair(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		sys, pr := p.Messages[0]["content"], p.Messages[1]["content"]
		out := `{"conflicts":[]}`
		switch {
		case strings.Contains(sys, "Contract extractor"):
			v := "0"
			if strings.Contains(pr, "base=1") {
				v = "1"
			}
			out = `{"claims":[{"key":"cell.base","value":"` + v + `","quote":"base=` + v + `"}]}`
		case strings.Contains(sys, "Coordinated contract resolution architect"):
			if !strings.Contains(pr, "d: base=0") {
				t.Error("missing decision anchor")
			}
			out = `{"policy":"retain approved base=0","targets":{"b":"replace base=1 with base=0"}}`
		case strings.Contains(sys, "Bounded contract repair engineer"):
			out = `{"edits":[{"old":"base=1","new":"base=0"}]}`
		case strings.Contains(sys, "coordinated transaction issue adversary"):
			out = `{"checks":[{"index":0,"status":"resolved","reason":"both now declare base=0"}]}`
		case strings.Contains(sys, "preservation adversary"):
			out = `{"accept":true,"reason":"tests retained"}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": out}})
	}))
	defer mock.Close()
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewServer(path)
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Running = true
	s.st.Nodes = []Node{{ID: "d", Kind: "decision", Status: "complete", Reviewed: true, Choice: "base=0", Alternatives: []string{"base=0", "base=2"}}, {ID: "b", Kind: "branch", Status: "complete", Reviewed: true, Description: "base=1", Findings: []string{"test B"}}}
	for i := 0; i < 100 && s.step(); i++ {
	}
	if s.st.Nodes[0].Status != "approval" || s.st.Running || s.st.Reconciliation.Passed || len(s.st.Reconciliation.Conflicts) == 0 {
		t.Fatalf("approval missing: %+v", s.st)
	}
	s = NewServer(path)
	if s.st.Nodes[0].Status != "approval" {
		t.Fatal("lost approval")
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/decision", strings.NewReader(`{"id":"d","choice":"base=0"}`)))
	if w.Code != 200 || s.st.Nodes[0].ReconcileChoice != "base=0" {
		t.Fatalf("approval failed %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < 100 && s.step(); i++ {
	}
	if !s.st.Reconciliation.Passed || s.st.Nodes[0].Choice != "base=0" || s.st.Nodes[1].Description != "base=0" {
		t.Fatalf("repair failed: %+v", s.st)
	}
}
