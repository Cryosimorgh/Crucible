package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLargeEvidence(t *testing.T) {
	doc := strings.Repeat("one step\n", 100)
	for _, end := range []int{80, 999} {
		call := func(sys, p string, out any, validate func() error) error {
			switch x := out.(type) {
			case *RubricResult:
				*x = RubricResult{ID: "R", Reason: "steps", Met: true, Line: 2, End: end}
			case *evidenceReview:
				if !strings.Contains(p, "one step") {
					t.Fatal("missing evidence")
				}
				pass := false
				*x = evidenceReview{Pass: &pass, Reason: "No inputs", Defect: "No expected output for step", Evidence: 1}
			}
			return validate()
		}
		v, e := judgeCriterion(call, RubricItem{ID: "R"}, doc, 0)
		if e != nil || v.Met || len(v.Quote) < 500 || !strings.Contains(doc, v.Quote) {
			t.Fatal(e, len(v.Quote), v.Met)
		}
	}
}
func TestComparisonCeiling(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.comparison = true
	s.st.Nodes = []Node{{Difficulty: 3}}
	s.st.Major.Metrics.Calls = 24
	_, err := s.model(context.Background(), "", "", "", "", "", "")
	if err == nil || !strings.Contains(err.Error(), "24 calls") || s.st.Major.Metrics.Calls != 24 {
		t.Fatal(err)
	}
}

// Optional local fixtures. The reviewer intentionally rejects every new finding.
// This checks retry plumbing and never asserts a real model's quality.
func TestReplayComparisons(t *testing.T) {
	dir := os.Getenv("CRUCIBLE_REPLAY_DIR")
	if dir == "" {
		t.Skip("optional comparison ZIPs")
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "Crucible-*.zip"))
	total := 0
	for _, path := range paths {
		z, e := zip.OpenReader(path)
		if e != nil {
			t.Fatal(e)
		}
		defer z.Close()
		f, e := z.Open("comparison.json")
		if e != nil {
			continue
		}
		var runs []BenchmarkRun
		if e = json.NewDecoder(f).Decode(&runs); e != nil {
			t.Fatal(e)
		}
		f.Close()
		for _, b := range runs {
			if b.Version != "v0.20" || b.Challenge == nil || b.Artifact == "" || b.JudgeError == "" && b.Status != "timed out" {
				continue
			}
			total++
			t.Run(b.Arm, func(t *testing.T) {
				mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var req struct {
						Messages []map[string]string `json:"messages"`
					}
					json.NewDecoder(r.Body).Decode(&req)
					sys, p := req.Messages[0]["content"], req.Messages[1]["content"]
					content := `{"pass":false,"reason":"mock rejection","defect":"simulated omitted input","evidence":1}`
					if strings.Contains(sys, "rubric evaluator") {
						id := strings.Split(strings.Split(p, "Criterion ")[1], ":")[0]
						content = `{"id":"` + id + `","line":1,"end":80,"met":true,"reason":"mock span"}`
					} else if !strings.Contains(sys, "adversarial verifier") {
						t.Error("unexpected generation")
					}
					json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}})
				}))
				defer mock.Close()
				s := NewServer(filepath.Join(t.TempDir(), "state.json"))
				s.st.Model = b.Model
				s.st.Provider = "ollama"
				s.st.Endpoint = mock.URL
				b.Provider = "ollama"
				b.EndpointDigest = digestText(mock.URL)
				s.st.Major.Benchmarks = []BenchmarkRun{b}
				resp := postJSON(t, s.handler(), "/api/benchmark/retry", map[string]any{"id": b.ID, "draft": b.Status == "timed out"})
				if resp.Code != 200 {
					t.Fatal(resp.Body.String())
				}
				waitTrial(t, s, func(bs []BenchmarkRun, busy bool) bool { return !busy })
				s.mu.Lock()
				defer s.mu.Unlock()
				v := s.st.Major.Benchmarks[0]
				if !v.Judged || v.Artifact != b.Artifact || v.Score != b.Score || v.Metrics != b.Metrics || b.Status == "timed out" && (v.Status != "partial draft" || v.PlanningGatesPassed) {
					t.Fatal(v.Status, v.Score, v.JudgeError)
				}
				for i, old := range b.Rubric {
					if !old.Unscored && v.Rubric[i].Reason != old.Reason {
						t.Fatal("changed prior review")
					}
				}
				t.Log("simulated review calls", v.JudgeMetrics.Calls)
			})
		}
	}
	if total == 0 {
		t.Fatal("missing replay fixtures")
	}
}
