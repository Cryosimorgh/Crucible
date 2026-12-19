package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProviderRetriesAndPermanentErrors(t *testing.T) {
	for _, status := range []int{503, 429, 401, 400} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					msg := "temporary"
					if status == 400 {
						msg = "maximum context length exceeded"
					}
					http.Error(w, msg, status)
					return
				}
				fmt.Fprint(w, `{"message":{"content":"OK"}}`)
			}))
			defer mock.Close()
			s := NewServer(filepath.Join(t.TempDir(), "state.json"))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
			defer cancel()
			out, err := s.model(ctx, mock.URL, "mock", "ollama", "", "test", "test")
			if status == 503 || status == 429 {
				if err != nil || out != "OK" || calls != 2 {
					t.Fatalf("%s %v %d", out, err, calls)
				}
			} else {
				if err == nil || calls != 1 {
					t.Fatalf("expected permanent error, %v %d", err, calls)
				}
				if status == 400 && !contextFailure(err) {
					t.Fatal(err)
				}
			}
		})
	}
}
func TestExtractionSubdividesOnProviderOverflow(t *testing.T) {
	calls, overflows := 0, 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		pr := p.Messages[1]["content"]
		calls++
		if len(pr) > 6500 {
			overflows++
			http.Error(w, "maximum context length exceeded", 400)
			return
		}
		var claims []Claim
		for _, v := range []string{"START_CONTRACT", "END_CONTRACT"} {
			if strings.Contains(pr, v) {
				claims = append(claims, Claim{v, "true", v})
			}
		}
		if claims == nil {
			claims = []Claim{}
		}
		b, _ := json.Marshal(map[string]any{"claims": claims})
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": string(b)}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Running = true
	s.st.Nodes = []Node{{ID: "a", Kind: "branch", Status: "complete", Reviewed: true, Description: "START_CONTRACT\n" + strings.Repeat("details of implementation\n", 900) + "END_CONTRACT"}}
	if !s.step() || len(s.st.Reconciliation.Claims["a"]) != 2 || overflows == 0 || calls > 30 {
		t.Fatalf("calls=%d overflows=%d claims=%+v error=%s", calls, overflows, s.st.Reconciliation.Claims, s.st.Error)
	}
}
func TestOversizedRepairStagedResumeAndFinalGate(t *testing.T) {
	calls, repairCalls, rejections := 0, 0, 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		sys, pr := p.Messages[0]["content"], p.Messages[1]["content"]
		calls++
		// Simulate a constrained local server and one genuinely rejected repair.
		if len(pr) > 15000 {
			http.Error(w, "context length exceeded", 400)
			return
		}
		out := `{"conflicts":[]}`
		switch {
		case strings.Contains(sys, "Contract extractor"):
			claims := []Claim{}
			for _, v := range []string{"0", "1"} {
				q := "BOARD_BASE=" + v
				if strings.Contains(pr, q) {
					claims = append(claims, Claim{"board.base", v, q})
				}
			}
			b, _ := json.Marshal(map[string]any{"claims": claims})
			out = string(b)
		case strings.Contains(sys, "Coordinated contract resolution architect"):
			targets := map[string]string{}
			for i := 0; i < 7; i++ {
				targets[fmt.Sprintf("n%d", i)] = "use BOARD_BASE=0 and preserve all tests"
			}
			b, _ := json.Marshal(Resolution{Policy: "BOARD_BASE=0 in all participants", Targets: targets})
			out = string(b)
		case strings.Contains(sys, "coordinated transaction issue adversary"):
			out = `{"checks":[{"index":0,"status":"resolved","reason":"every staged node declares BOARD_BASE=0"}]}`
		case strings.Contains(sys, "Bounded contract repair engineer"):
			repairCalls++
			source := strings.SplitN(pr, "SOURCE:\n", 2)
			out = `{"edits":[]}`
			if len(source) == 2 && strings.Contains(source[1], "BOARD_BASE=1") {
				out = `{"edits":[{"old":"BOARD_BASE=1","new":"BOARD_BASE=0"}]}`
			}
		case strings.Contains(sys, "bounded repair preservation adversary"):
			if rejections == 0 {
				rejections++
				out = `{"accept":false,"reason":"reconsider correction and preserve tests"}`
			} else {
				out = `{"accept":true,"reason":"grounded edit preserves other requirements"}`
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
	var before []string
	for i := 0; i < 7; i++ {
		id := fmt.Sprintf("n%d", i)
		v := "1"
		if i == 0 {
			v = "0"
		}
		desc := "BOARD_BASE=" + v + "\n" + strings.Repeat("Preserve implementation and acceptance test details.\n", 220)
		before = append(before, desc)
		s.st.Nodes = append(s.st.Nodes, Node{ID: id, Kind: "branch", Status: "complete", Reviewed: true, Description: desc})
		claims[id] = []Claim{{"board.base", v, "BOARD_BASE=" + v}}
	}
	// Seed the existing extraction checkpoint: more than 48 KB of source.
	s.st.Reconciliation = Reconciliation{Digest: specDigest(s.st.Nodes), Claims: claims}
	restarted := false
	for i := 0; i < 300 && s.step(); i++ {
		a := s.st.Reconciliation
		if a.RepairWork != nil && len(a.RepairWork.Staged) > 0 && !restarted {
			for j, n := range s.st.Nodes {
				if n.Description != before[j] {
					t.Fatal("partial repair published")
				}
			}
			s = NewServer(path)
			if s.st.Reconciliation.RepairWork == nil || len(s.st.Reconciliation.RepairWork.Staged) == 0 {
				t.Fatal("staged work lost")
			}
			s.st.Running = true
			restarted = true
		}
	}
	if !restarted || !s.st.Reconciliation.Passed || s.st.Reconciliation.Round != 1 || len(s.st.Reconciliation.History) != 6 || rejections != 1 {
		t.Fatalf("restarted=%v passed=%v round=%d history=%d calls=%d repairs=%d error=%s", restarted, s.st.Reconciliation.Passed, s.st.Reconciliation.Round, len(s.st.Reconciliation.History), calls, repairCalls, s.st.Error)
	}
	for i, n := range s.st.Nodes {
		if n.Description != strings.Replace(before[i], "BOARD_BASE=1", "BOARD_BASE=0", 1) {
			t.Fatal("unrelated source changed", n.ID)
		}
	}
}
func TestConflictGroupingDoesNotLoseReports(t *testing.T) {
	var cs []Conflict
	for i := 0; i < 209; i++ {
		cs = append(cs, Conflict{"board.base", []string{"a", "b"}, fmt.Sprintf("report %d", i%3)})
	}
	jobs := repairJobs(cs, map[string]bool{"a": true, "b": true})
	if len(jobs) != 2 {
		t.Fatalf("expected one job per node, got %d", len(jobs))
	}
	for _, j := range jobs {
		for i := 0; i < 3; i++ {
			if !strings.Contains(j.Conflicts[0].Reason, fmt.Sprintf("report %d", i)) {
				t.Fatal("lost reason")
			}
		}
	}
}
func TestRejectedRepairDoesNotMutate(t *testing.T) {
	n := Node{ID: "a", Description: "old", Findings: []string{"acceptance test"}}
	call := func(sys, pr string, out any, validate func() error) error {
		data := `{"edits":[{"old":"old","new":"new"}]}`
		if strings.Contains(sys, "preservation adversary") {
			data = `{"accept":false,"reason":"test lost"}`
		}
		if e := json.Unmarshal([]byte(data), out); e != nil {
			return e
		}
		return validate()
	}
	got, err := repairWindow(call, n, "test", "old")
	if err == nil || got.Description != "old" || got.Findings[0] != "acceptance test" {
		t.Fatal(got, err)
	}
}
