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

func TestLearningLoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewServer(path)
	c := challenge("snake game", "contracts")
	s.st.Topic = c.Prompt
	s.st.Major.Trace.Issues = []string{"untested tail transition"}
	s.st.Major.Revisions = []Revision{{ID: "V1", Request: "use deterministic input replay", Status: "accepted"}, {ID: "V2", Request: "rejected change", Status: "rejected"}}
	s.st.Major.Benchmarks = []BenchmarkRun{
		{ID: "oldD", Arm: "D", Status: "partial draft", Error: "Comparison stopped after 32 calls", PromptDigest: digestText(c.Prompt)},
		{ID: "oldC", Arm: "C", Status: "failed", Error: "HTTP 429", PromptDigest: digestText(c.Prompt)},
		{ID: "other", Arm: "C", Status: "failed", Error: "unrelated private data", PromptDigest: digestText("different")},
	}
	s.saveLocked()
	s = NewServer(path)
	var capture string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if strings.Contains(in.Messages[0]["content"], "planning agent") {
			capture = in.Messages[1]["content"]
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"summary":"engine","difficulty":2,"complete":true,"findings":["test turn"]}`}})
	}))
	defer mock.Close()
	s.researchTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" {
			return testResponse(200, `{"items":[]}`), nil
		}
		return testResponse(200, `{"query":{"pages":[{"title":"Movement","fullurl":"https://en.wikipedia.org/wiki/Movement","extract":"Immutable board reducer before movement."}]}}`), nil
	})
	run := s.newBenchmarkLocked(c, "D", "Full Crucible")
	run.Batch = "test"
	run.Policy.Research = true
	v := s.generate(context.Background(), run, c, modelConfig{endpoint: mock.URL, provider: "ollama", model: "test"}, "")
	for _, part := range []string{"untested tail", "deterministic input", "budget", "HTTP 429", "Immutable board reducer"} {
		if !strings.Contains(capture, part) {
			t.Fatalf("missing %q in first plan prompt, error %s", part, v.Error)
		}
	}
	if strings.Contains(capture, "unrelated private data") || strings.Contains(capture, "rejected change") || len(v.Research) == 0 || len(v.Inputs) < 4 {
		t.Fatal("input scope")
	}
}
func TestMapValidation(t *testing.T) {
	for _, nodes := range [][]Node{{{ID: "A"}, {ID: "A"}}, {{ID: "A"}, {ID: "B", Parent: "C"}}, {{ID: "A"}, {ID: "B", Parent: "C"}, {ID: "C", Parent: "B"}}} {
		if _, e := treeData(nodes, "Example"); e == nil {
			t.Fatal("invalid map accepted")
		}
	}
}
func TestArchifyReplay(t *testing.T) {
	path := os.Getenv("CRUCIBLE_MAP_FIXTURE")
	if path == "" {
		t.Skip("optional comparison export")
	}
	z, e := zip.OpenReader(path)
	if e != nil {
		t.Fatal(e)
	}
	defer z.Close()
	f, e := z.Open("comparison.json")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var runs []BenchmarkRun
	if e = json.NewDecoder(f).Decode(&runs); e != nil {
		t.Fatal(e)
	}
	for _, v := range runs {
		if v.Arm == "D" {
			tree, e := treeData(graphNodes(v), v.Challenge.Prompt)
			if e != nil || len(tree.Nodes) != v.NodeCount+1 {
				t.Fatal(e, len(tree.Nodes))
			}
			if dst := os.Getenv("CRUCIBLE_MAP_OUTPUT"); dst != "" {
				data, _ := json.MarshalIndent(tree, "", "  ")
				if err := os.WriteFile(dst, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			return
		}
	}
	t.Fatal("no D")
}
func TestBlockedStrategyResearch(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	p := defaultPolicy()
	p.Research = true
	s.st.Major.Policy = &p
	s.researchTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.github.com" {
			return testResponse(200, `{"items":[]}`), nil
		}
		return testResponse(200, `{"query":{"pages":[{"title":"Movement","fullurl":"https://example.com/guide","extract":"Check collision after tail removal."}]}}`), nil
	})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		if !strings.Contains(req.Messages[1]["content"], "after tail removal") {
			t.Error("missing issue evidence")
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"verdict":"expand","rationale":"repair the collision test","expansions":[{"title":"Tail collision","description":"Test a U turn on the tick the tail leaves","gap":"vacating tail","difficulty":2,"benefit":9,"mandatory":true}]}`}})
	}))
	defer mock.Close()
	r := s.recoverReview(modelConfig{endpoint: mock.URL, model: "test", provider: "ollama"}, "snake", Node{ID: "N0001"}, Review{Verdict: "block", Rationale: "tail collision conflict"})
	if r.Verdict != "expand" || !strings.Contains(s.st.Major.Research[0].Query, "tail") {
		t.Fatal(r)
	}
}
