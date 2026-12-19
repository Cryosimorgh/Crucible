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

func TestDiscovery23(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other/models" {
			if r.Header.Get("Authorization") != "" {
				t.Error("credential leak")
			}
			http.Error(w, "denied", 401)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			http.Error(w, "denied", 401)
			return
		}
		switch r.URL.Path {
		case "/agent/v1/models":
			w.Write([]byte(`{"data":[{"id":"z"},{"id":"b"},{"id":"z"}]}`))
		case "/api/tags":
			w.Write([]byte(`{"models":[{"name":"qwen:7b"}]}`))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.apiKey = "test-secret"
	s.st.Provider = "openai"
	s.st.Endpoint = mock.URL + "/agent/v1"
	h := s.handler()
	for _, v := range []struct {
		provider, path, key, result string
		code                        int
	}{{"openai", "/agent/v1", "", "[\"b\",\"z\"]", 200}, {"ollama", "/api/chat", "test-secret", "qwen:7b", 200}, {"openai", "/other", "", "denied", 401}} {
		m := map[string]string{"provider": v.provider, "endpoint": mock.URL + v.path}
		if v.key != "" {
			m["api_key"] = v.key
		}
		r := postJSON(t, h, "/api/models", m)
		if r.Code != v.code || !strings.Contains(r.Body.String(), v.result) {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	t.Setenv("CRUCIBLE_API_BASE", s.st.Endpoint)
	t.Setenv("CRUCIBLE_API_KEY", "test-secret")
	s.saveLocked()
	if NewServer(s.file).apiKey != "test-secret" || environmentKey(mock.URL) != "" {
		t.Fatal("key scope")
	}
}
func TestReviewRouting23(t *testing.T) {
	base := Node{Title: "Table", Status: "complete", Depth: 1, Difficulty: 2, Findings: []string{"source"}, Baseline: "verified"}
	if routeFor(base, false, Routing{}).Members != 0 {
		t.Fatal("baseline")
	}
	base.Title = "Security architecture"
	r := routeFor(base, false, Routing{})
	if !r.Challenge || r.Members == 0 || !strings.Contains(reviewRolesFor(r, false)[0], "adversarial") {
		t.Fatal(r)
	}
	if routeFor(base, false, Routing{Full: true}).Members != 3 {
		t.Fatal("full")
	}
	src := ResearchSource{URL: "https://example.test/doc", Excerpt: "Reference for a stable and well tested baseline."}
	src.ContentHash = digestText(src.Excerpt)
	pins := []Baseline{{"Table", src.URL, src.ContentHash}}
	match := func() string { return matchedBaseline("Table", []ResearchRun{{Sources: []ResearchSource{src}}}, pins) }
	if match() == "" {
		t.Fatal("missing match")
	}
	src.Excerpt += " changed"
	if match() != "" {
		t.Fatal("stale source")
	}
}
func TestHookAndMemory23(t *testing.T) {
	dir := t.TempDir()
	s := NewServer(filepath.Join(dir, "state.json"))
	g := s.store
	if e := g.save(SharedData{Knowledge: "prefer stable interfaces", Skills: map[string]string{"lint": "test empty input"}}); e != nil {
		t.Fatal(e)
	}
	s.st.Routing.DisableMemory = true
	s.rememberRun(BenchmarkRun{Error: "429"})
	if len(g.data.Lessons) > 0 {
		t.Fatal("memory disabled")
	}
	s.st.Routing.DisableMemory = false
	g.remember(BenchmarkRun{Error: "429 hidden project name"})
	testBin, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	if e := atomicJSON(filepath.Join(g.dir, "tools.json"), Catalog{Tools: []ExternalTool{{Name: "probe", Program: testBin, Args: []string{"-test.run=^TestProbe23$"}}}}); e != nil {
		t.Fatal(e)
	}
	s.store = openStore(g.dir)
	text, _, _ := s.extraInputs("app", Node{})
	if !strings.Contains(text, "queue pressure") || strings.Contains(text, "hidden project") || strings.Contains(text, "tool invoked") {
		t.Fatal(text)
	}
	s.st.Routing.Enabled = []string{"tool:probe", "skill:lint"}
	t.Setenv("CRUCIBLE_API_KEY", "secret")
	text, _, _ = s.extraInputs("app", Node{})
	if !strings.Contains(text, "tool invoked") || !strings.Contains(text, "test empty") || strings.Contains(text, "secret") {
		t.Fatal(text)
	}
}
func TestProbe23(t *testing.T) {
	if os.Getenv("CRUCIBLE_API_KEY") == "" {
		os.Stdout.WriteString("tool invoked")
	}
}
func TestChessRouting23(t *testing.T) {
	path := os.Getenv("CHESS_REPLAY")
	if path == "" {
		t.Skip()
	}
	z, e := zip.OpenReader(path)
	if e != nil {
		t.Fatal(e)
	}
	defer z.Close()
	f, _ := z.Open("comparison.json")
	defer f.Close()
	var runs []BenchmarkRun
	if e = json.NewDecoder(f).Decode(&runs); e != nil {
		t.Fatal(e)
	}
	nodes := runs[3].PlanNodes
	if !relatedProposal(nodes[6].Title, nodes[8].Title) || !relatedProposal(nodes[8].Title, nodes[11].Title) {
		t.Fatal("missed overlapping proposals")
	}
	calls, skip, adversarial := 0, 0, 0
	for _, n := range nodes {
		r := routeFor(n, false, Routing{})
		calls += r.Members
		if r.Challenge {
			adversarial++
			calls++
		}
		if r.Members == 0 {
			skip++
		}
	}
	t.Log(len(nodes), calls, skip, adversarial)
	for i := range nodes {
		nodes[i].Reviewed = false
	}
	grouped, full := 0, 0
	for i, n := range nodes {
		if n.Reviewed || n.Status != "complete" {
			continue
		}
		group := reviewGroup(nodes, i, Routing{}, 0)
		for _, j := range group {
			nodes[j].Reviewed = true
		}
		grouped += len(reviewRolesFor(routeFor(n, false, Routing{}), false))
	}
	for _, n := range nodes {
		if n.Status == "complete" {
			full += len(reviewRolesFor(routeFor(n, false, Routing{Full: true}), false))
		}
	}
	t.Log("Projected review requests on completed nodes", grouped, full)
	if grouped >= full {
		t.Fatal("did not reduce reviews")
	}
}
func TestAdversaryBeforeCouncil23(t *testing.T) {
	var count int
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Messages []map[string]string }
		json.NewDecoder(r.Body).Decode(&in)
		if count == 0 && !strings.Contains(in.Messages[0]["content"], "adversarial") {
			t.Error("wrong order")
		}
		if count > 0 && !strings.Contains(in.Messages[1]["content"], "counterexample 71") {
			t.Error("challenge not sent")
		}
		count++
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"verdict":"accept","rationale":"counterexample 71","expansions":[]}`}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Provider = "ollama"
	s.st.Model = "mock"
	s.runContext = context.Background()
	s.st.Nodes = []Node{{ID: "N1", Status: "complete", Kind: "branch", Title: "Root"}}
	s.mu.Lock()
	if !s.reviewLocked(0, false) || count != 3 {
		t.Fatal(count)
	}
}

func TestGroupedReview23(t *testing.T) {
	nodes := []Node{}
	rs := map[string]Review{}
	for _, id := range []string{"N2", "N3", "N4"} {
		nodes = append(nodes, Node{ID: id, Title: "Layout " + id, Depth: 1, Kind: "branch", Parent: "N1", Status: "complete", Difficulty: 5})
		rs[id] = Review{Verdict: "accept", Rationale: "Checked " + id}
	}
	delete(rs, "N2")
	rs["wrong"] = Review{Verdict: "accept", Rationale: "wrong id"}
	if validateGroup(rs, nodes) == nil {
		t.Fatal("accepted wrong id")
	}
	delete(rs, "wrong")
	rs["N2"] = Review{Verdict: "accept", Rationale: "Checked N2"}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := json.Marshal(map[string]any{"reviews": rs})
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": string(payload)}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Provider = "ollama"
	s.st.Model = "mock"
	s.runContext = context.Background()
	s.st.Nodes = nodes
	indexes := reviewGroup(nodes, 0, Routing{}, 0)
	if len(indexes) != 3 {
		t.Fatal(indexes)
	}
	s.mu.Lock()
	if !s.groupReviewLocked(indexes) {
		t.Fatal("failed review")
	}
	for _, n := range nodes {
		if !n.Reviewed || n.Route == nil || !strings.Contains(n.Route.Reason, "siblings") {
			t.Fatal(n.ID)
		}
	}
}
