package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommittedPlatform(t *testing.T) {
	n := Node{Title: "Platform & Language Decision", Kind: "branch", Status: "complete", Description: "Options\nCOMMIT: Option B — JavaScript + HTML5 Canvas is chosen."}
	var r planReply
	json.Unmarshal([]byte(`{"decision":{"question":"Which platform and language should the Snake game be built on?"}}`), &r)
	if checkDecisions(r, commitments([]Node{n})) == nil {
		t.Fatal("reopened N0006")
	}
	n.Status = "queued"
	if checkDecisions(r, commitments([]Node{n})) != nil {
		t.Fatal("unresolved decision suppressed")
	}
	n.Status = "complete"
	r.Decision.Question = "Where should user data be stored?"
	if checkDecisions(r, commitments([]Node{n})) != nil {
		t.Fatal("unrelated approval suppressed")
	}
}
func TestCombineWindows(t *testing.T) {
	doc := "First rule\n" + strings.Repeat("middle\n", 1900) + "Last rule"
	call := func(sys, p string, out any, validate func() error) error {
		switch x := out.(type) {
		case *RubricResult:
			*x = RubricResult{ID: "R", Reason: "partial", Met: true, Line: 1}
			if strings.Contains(p, "Last rule") {
				x.Line = strings.Count(p, "\n") - 1
			}
		case *evidenceReview:
			if !strings.Contains(p, "First rule") || !strings.Contains(p, "Last rule") {
				t.Fatal("lost distant evidence")
			}
			pass := true
			*x = evidenceReview{Pass: &pass, Reason: "Both rules present"}
		}
		return validate()
	}
	v, e := judgeCriterion(call, RubricItem{ID: "R"}, doc, 0)
	if e != nil || !v.Met || len(v.Sources) != 2 || v.Sources[1] != "Last rule" {
		t.Fatal(e, v)
	}
}
func TestPartialReviewContinues(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		content := `{"id":"wrong","met":true,"line":999,"reason":"invalid"}`
		if strings.Contains(p.Messages[1]["content"], "R02") {
			content = `{"id":"R02","met":false,"reason":"missing second feature"}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	c := challenge("snake", "first\nsecond")
	run := s.evaluate(context.Background(), BenchmarkRun{ID: "example", Artifact: "snake", Challenge: &c}, modelConfig{endpoint: mock.URL, model: "test", provider: "ollama"}, defaultPolicy())
	if run.Judged || len(run.Rubric) != 2 || !run.Rubric[0].Unscored || run.Rubric[1].Unscored || run.JudgeMetrics.Calls != 4 {
		t.Fatal(run.Rubric, run.JudgeError, run.JudgeMetrics)
	}
}
