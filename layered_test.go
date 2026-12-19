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

func TestLayeredConvergence(t *testing.T) {
	var calls []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		system, prompt := p.Messages[0]["content"], p.Messages[1]["content"]
		content := ""
		if strings.Contains(system, "Contract extractor") {
			content = `{"claims":[]}`
		} else if strings.Contains(system, "adversary") {
			content = `{"conflicts":[]}`
		} else if strings.Contains(system, "independent") {
			calls = append(calls, "review")
			content = `{"verdict":"accept","rationale":"adequate","expansions":[]}`
			if strings.Contains(prompt, "Title:Rules") && strings.Contains(system, "architect") {
				content = `{"verdict":"expand","rationale":"missing invalid moves","expansions":[{"title":"Invalid moves","description":"Specify occupied cell rejection","gap":"occupied cell rejection missing","benefit":8,"difficulty":3,"mandatory":true}]}`
			}
		} else if strings.Contains(prompt, "Depth: 0") {
			calls = append(calls, "root")
			content = `{"summary":"Game scope","difficulty":3,"branches":[{"title":"Rules","description":"Win and draw","difficulty":3},{"title":"UI","description":"Board","difficulty":2}],"complete":true}`
		} else {
			calls = append(calls, "plan")
			content = `{"summary":"Implementation and acceptance test","difficulty":2,"branches":[{"title":"Unsolicited child","description":"do not admit"}],"findings":["test behavior"],"complete":true}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": content}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Topic = "tic tac toe"
	s.st.Running = true
	s.newNodeLocked(Node{Title: "Root", Kind: "branch", Status: "queued"})
	for i := 0; i < 30 && s.step(); i++ {
	}
	if s.st.Phase != "reviewed draft" || s.st.Layer != 2 || len(s.st.Nodes) != 4 {
		t.Fatalf("phase %s layer %d nodes %v calls %v", s.st.Phase, s.st.Layer, s.st.Nodes, calls)
	}
	if strings.Join(calls[:6], ",") != "root,review,review,review,plan,plan" {
		t.Fatal(calls)
	}
	for _, n := range s.st.Nodes {
		if !n.Reviewed {
			t.Fatal(n)
		}
	}
	restored := NewServer(s.file)
	if restored.st.Phase != "reviewed draft" || restored.st.Layer != 2 {
		t.Fatal("checkpoint missing")
	}
}
func TestCostAndMandatory(t *testing.T) {
	e := Expansion{Benefit: 2, Difficulty: 2}
	if !eligible(e, 0) && eligible(e, 4) {
		t.Fatal("cost regression")
	}
	if eligible(e, 4) {
		t.Fatal("low value accepted")
	}
	e.Mandatory = true
	if !eligible(e, 20) {
		t.Fatal("mandatory requirement lost")
	}
	if expansionCost(5) <= expansionCost(4) {
		t.Fatal("non-increasing cost")
	}
}
func TestLegacyArchive(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Engine = 0
	s.st.Topic = "old"
	s.newNodeLocked(Node{Title: "Legacy", Kind: "branch", Status: "queued"})
	if s.step() {
		t.Fatal("legacy ran")
	}
	if err := s.archiveLocked(); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(s.file + ".archive-*.json")
	if len(files) != 1 {
		t.Fatal(files)
	}
	b, _ := os.ReadFile(files[0])
	if !strings.Contains(string(b), "Legacy") || s.st.Engine != 6 || len(s.st.Nodes) != 1 {
		t.Fatal("archive not preserved")
	}
}
func TestApprovalBarrier(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Nodes = []Node{{ID: "a", Kind: "branch", Status: "complete", Depth: 0}, {ID: "b", Kind: "decision", Status: "approval", Depth: 1}, {ID: "c", Kind: "branch", Status: "queued", Depth: 1}}
	s.st.Running = true
	if s.step() || s.st.Layer != 0 || s.st.Phase != "waiting" {
		t.Fatal(s.st)
	}
}
func TestRepeatedMandatoryGapBlocks(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Nodes = []Node{{ID: "a", Kind: "branch", Title: "Rules", Status: "complete", Depth: 0, Reviewed: true, Proposals: []Expansion{{Title: "Rules", Gap: "same", Mandatory: true}}}}
	if s.step() || s.st.Phase != "blocked: unresolved gap" {
		t.Fatal(s.st)
	}
}
