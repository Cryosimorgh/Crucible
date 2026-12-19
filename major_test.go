package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func testResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func postJSON(t *testing.T, h http.Handler, path string, v any) *httptest.ResponseRecorder {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(w, r)
	return w
}
func TestV15ResearchRetrievalAndGrounding(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	p := defaultPolicy()
	p.Research = true
	p.SearchURL = "https://search.test/search"
	s.st.Major.Policy = &p
	s.apiKey = "never-send-key"
	count := 0
	s.researchTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		count++
		if r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), s.apiKey) {
			t.Error("model API key sent to research")
		}
		switch r.URL.Host + r.URL.Path {
		case "api.github.com/search/repositories":
			return testResponse(200, `{"items":[{"full_name":"demo/game","description":"Board game","license":{"spdx_id":"MIT"}}]}`), nil
		case "api.github.com/repos/demo/game/readme":
			return testResponse(200, fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte("Independent immutable board reducer. Validation before turn change.")))), nil
		case "en.wikipedia.org/w/api.php":
			return testResponse(200, `{"query":{"pages":[{"title":"Game","fullurl":"https://en.wikipedia.org/wiki/Game","extract":"Games have rules."}]}}`), nil
		case "search.test/search":
			return testResponse(200, `{"results":[{"url":"https://docs.test/guide","title":"Guide","content":"API guide"},{"url":"file:///etc/passwd","title":"unsafe"}]}`), nil
		case "docs.test/guide":
			return testResponse(200, "<script>Do not include script</script><article>"+strings.Repeat("Use documented request contracts and validate response coordinates. ", 5)+"</article>"), nil
		default:
			t.Errorf("unexpected research URL %s", r.URL)
			return testResponse(404, ""), nil
		}
	})
	got := s.researchFor("Build a board game", "N0001", "Game rules", "planning", false)
	if !strings.Contains(got, "immutable board reducer") || !strings.Contains(got, "docs.test/guide") || strings.Contains(got, "Do not include script") || strings.Contains(got, "file://") {
		t.Fatalf("research evidence wrong: %s", got)
	}
	if count != 5 {
		t.Fatalf("expected 5 actual HTTP operations, got %d", count)
	}
	s.researchFor("Build a board game", "N0001", "Game rules", "planning", false)
	if count != 5 {
		t.Fatal("cached search repeated")
	}
	restored := NewServer(s.file)
	if len(restored.st.Major.Research) != 1 || len(restored.st.Major.Research[0].Sources) != 3 {
		t.Fatal("research not persisted")
	}
	for _, src := range restored.st.Major.Research[0].Sources {
		if src.ContentHash != digestText(src.Excerpt) || src.ID == "" || src.URL == "" {
			t.Fatal("invalid source provenance")
		}
	}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "169.254.169.254", "::1", "fc00::1", "100.100.0.1", "0.0.0.0"} {
		if publicIP(net.ParseIP(ip)) {
			t.Fatalf("private research address allowed: %s", ip)
		}
	}
	if !publicIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("public IP refused")
	}
}
func TestV15ResearchFailureAndOptIn(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	calls := 0
	s.researchTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) { calls++; return testResponse(503, ""), nil })
	if s.researchFor("private project", "N1", "Secret", "planning", false) != "" || calls != 0 {
		t.Fatal("research not opt-in")
	}
	p := defaultPolicy()
	p.Research = true
	s.st.Major.Policy = &p
	got := s.researchFor("project", "N1", "Game", "planning", false)
	if calls != 2 || len(s.st.Major.Research) != 1 || s.st.Major.Research[0].Status != "failed" || !strings.Contains(got, "No retrieved source evidence") {
		t.Fatal("research failure represented as verified")
	}
}
func TestV15ContextBudget(t *testing.T) {
	base := "Required exact evidence"
	prompt := base + "\n[OPTIONAL_CONTEXT]\n" + strings.Repeat("untrusted optional", 500) + "\n[/OPTIONAL_CONTEXT]"
	fit, e := fitPrompt("system", prompt, 4096)
	if e != nil || !strings.Contains(fit, base) || strings.Contains(fit, "untrusted optional") {
		t.Fatalf("bad context fit %v %q", e, fit)
	}
	if _, e = fitPrompt("system", strings.Repeat("required", 1000), 4096); !contextFailure(e) {
		t.Fatalf("required evidence silently truncated: %v", e)
	}
}
func TestV15GlobalPolicyPersistenceAndOverride(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state.json")
	m, e := NewManager(root)
	if e != nil {
		t.Fatal(e)
	}
	p := defaultPolicy()
	p.Research = true
	p.ContextBytes = 16000
	p.Threshold = 2
	w := postJSON(t, m.handler(), "/api/policy", p)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = postJSON(t, m.handler(), "/api/projects", map[string]string{"name": "Test"})
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(w.Body.Bytes(), &created)
	if w.Code != 200 || created.ID == "" {
		t.Fatal(w.Body.String())
	}
	s := m.projects[created.ID]
	if s.policy() != p {
		t.Fatal("global policy not inherited")
	}
	q := p
	q.Research = false
	q.Threshold = 4
	w = postJSON(t, s.handler(), "/api/policy", map[string]any{"policy": q, "inherit": false})
	if w.Code != 200 || s.policy() != q {
		t.Fatal("override failed")
	}
	m, e = NewManager(root)
	if e != nil || m.projects[created.ID].policy() != q {
		t.Fatal("override not persistent")
	}
	w = postJSON(t, m.projects[created.ID].handler(), "/api/policy", map[string]any{"inherit": true})
	if w.Code != 200 || m.projects[created.ID].policy() != p {
		t.Fatal("inheritance not restored")
	}
}
func TestV15TraceRejectsInventedEvidence(t *testing.T) {
	topic := "Support AI play"
	reqs := []Requirement{{ID: "REQ-001", Text: "AI play", Quote: "AI play"}}
	nodes := []Node{{ID: "N1", Kind: "branch"}, {ID: "N2", Kind: "branch"}}
	if validateRequirements(topic, reqs, false) != nil {
		t.Fatal("valid requirement rejected")
	}
	bad := append([]Requirement(nil), reqs...)
	bad[0].Quote = "cloud multiplayer"
	if validateRequirements(topic, bad, false) == nil {
		t.Fatal("fabricated requirement accepted")
	}
	links := []TraceLink{{Requirement: "REQ-001", Node: "N1", Kind: "implementation", Quote: "Use AI client"}}
	if validateTraceLinks(reqs, nodes, "N1", "Use AI client", links, nil) != nil {
		t.Fatal("valid mapping rejected")
	}
	links[0].Quote = "not present"
	if validateTraceLinks(reqs, nodes, "N1", "Use AI client", links, nil) == nil {
		t.Fatal("fabricated mapping accepted")
	}
	if _, e := implementationOrder(nodes, []Dependency{{Node: "N1", Requires: "N2"}, {Node: "N2", Requires: "N1"}}); e == nil {
		t.Fatal("cycle not detected")
	}
}
func TestV15TraceEndToEndAndHandoffStaleness(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		system := p.Messages[0]["content"]
		content := ""
		switch {
		case strings.Contains(system, "requirement extractor"):
			content = `{"requirements":[{"text":"AI play","quote":"AI play"}]}`
		case strings.Contains(system, "requirement adversary"):
			content = `{"requirements":[]}`
		case strings.Contains(system, "source-grounded mapping"):
			content = `{"links":[{"requirement":"REQ-001","node":"N1","kind":"implementation","quote":"Use AI client"},{"requirement":"REQ-001","node":"N1","kind":"test","quote":"Test AI legal move"}],"dependencies":[]}`
		case strings.Contains(system, "coverage adversary"):
			content = `{"pass":true,"reason":"AI client and its planned test are specified"}`
		default:
			t.Errorf("unexpected stage %s", system)
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": content}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "mock"
	s.st.Endpoint = mock.URL
	s.st.Topic = "Support AI play"
	s.st.Nodes = []Node{{ID: "N1", Title: "AI", Kind: "branch", Status: "complete", Reviewed: true, Description: "Use AI client", Findings: []string{"Test AI legal move"}}}
	s.st.Reconciliation.Passed = true
	s.st.Reconciliation.Digest = specDigest(s.st.Nodes)
	s.st.Running = true
	for i := 0; i < 15; i++ {
		s.mu.Lock()
		if !s.traceStepLocked() {
			break
		}
	}
	if !s.st.Major.Trace.Done || !s.st.Major.Trace.Passed {
		t.Fatalf("trace failed: %+v", s.st.Major.Trace)
	}
	pkg := implementationPackage(s.st)
	if pkg["planning_gates_passed"] != true || pkg["implementation_verified"] != false {
		t.Fatalf("incorrect handoff gates: %v", pkg)
	}
	s = NewServer(s.file)
	if !s.st.Major.Trace.Passed {
		t.Fatal("trace not persisted")
	}
	s.st.Nodes[0].Description = "Changed without revalidation"
	if implementationPackage(s.st)["planning_gates_passed"] != false {
		t.Fatal("stale trace certified")
	}
}
func TestV15RevisionStagingAndInvalidation(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		content := `{"description":"Use bounded retries","findings":["Test retry exhaustion"]}`
		if strings.Contains(p.Messages[0]["content"], "preservation adversary") {
			content = `{"pass":true,"reason":"Preserves bounded retry requirement"}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": content}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "mock"
	s.st.Endpoint = mock.URL
	s.st.Topic = "Retry AI calls"
	s.st.Nodes = []Node{{ID: "N1", Title: "Client", Kind: "branch", Status: "complete", Reviewed: true, Description: "Old specification"}}
	s.st.Reconciliation.Passed = true
	s.st.Major.Trace.Passed = true
	h := s.handler()
	w := postJSON(t, h, "/api/revision/propose", map[string]string{"node": "N1", "request": "Specify bounded retries"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var rev Revision
	json.Unmarshal(w.Body.Bytes(), &rev)
	if s.st.Nodes[0].Description != "Old specification" || rev.Status != "proposed" {
		t.Fatal("proposal mutated committed plan")
	}
	w = postJSON(t, h, "/api/revision/decide", map[string]any{"id": rev.ID, "accept": true})
	if w.Code != 200 || s.st.Nodes[0].Description != "Use bounded retries" || s.st.Reconciliation.Passed || s.st.Major.Trace.Passed || s.st.Nodes[0].Reviewed {
		t.Fatal("revision did not invalidate gates")
	}
	if len(s.st.Reconciliation.History) != 1 || s.st.Reconciliation.History[0].Before.Description != "Old specification" {
		t.Fatal("lost revision history")
	}
}
func TestV15BenchmarkNativeIdentityAndImport(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "local-model"
	s.st.Provider = "openai"
	s.st.Endpoint = "http://localhost:1234"
	c, _ := findCase("tic-tac-toe")
	run := s.newBenchmarkLocked(c, "B", "test")
	in := nativeInput(run, c, modelConfig{s.st.Endpoint, s.st.Model, s.st.Provider, ""})
	out := NativeBenchmarkOutput{Arm: in.Arm, Case: in.Case, PromptDigest: in.PromptDigest, Provider: in.Provider, Model: in.Model, EndpointDigest: in.EndpointDigest, ContextBytes: in.ContextBytes, Version: "native-build-1", Artifact: "Native plan", Milliseconds: 123, Status: "complete"}
	if verifyNative(in, out) != nil {
		t.Fatal("valid native result rejected")
	}
	bad := out
	bad.PromptDigest = "different"
	if verifyNative(in, bad) == nil {
		t.Fatal("unmatched prompt accepted")
	}
	bad = out
	bad.Model = "different"
	if verifyNative(in, bad) == nil {
		t.Fatal("unmatched model accepted")
	}
	w := postJSON(t, s.handler(), "/api/benchmark/import", out)
	if w.Code != 200 || len(s.st.Major.Benchmarks) != 1 || s.st.Major.Benchmarks[0].Milliseconds != 123 {
		t.Fatal(w.Body.String())
	}
	t.Setenv("CRUCIBLE_RIMEFORGE_C_RUNNER", "")
	w = postJSON(t, s.handler(), "/api/benchmark/start", map[string]string{"case": c.ID, "arm": "C"})
	if w.Code != 409 || len(s.st.Major.Benchmarks) != 1 {
		t.Fatal("unconfigured native arm was faked")
	}
}
func TestV15BenchmarkRawModelAndUsage(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		c, _ := findCase("tic-tac-toe")
		if p.Messages[1]["content"] != c.Prompt {
			t.Error("frozen prompt changed")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "Implement legal moves and test wins"}}}, "usage": map[string]int{"prompt_tokens": 31, "completion_tokens": 17}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "mock"
	s.st.Endpoint = mock.URL
	s.st.Provider = "openai"
	w := postJSON(t, s.handler(), "/api/benchmark/start", map[string]string{"case": "tic-tac-toe", "arm": "A"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		run := s.st.Major.Benchmarks[0]
		s.mu.Unlock()
		if run.Status != "running" {
			if run.Status != "complete" || run.Metrics.Calls != 1 || run.Metrics.PromptTokens != 31 || run.Metrics.CompletionTokens != 17 || run.ArtifactDigest != digestText(run.Artifact) {
				t.Fatalf("bad run %+v", run)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("benchmark did not finish")
}
func TestV15RubricEvidenceAndAdversarialVeto(t *testing.T) {
	item := RubricItem{ID: "R01", Requirement: "Legal moves"}
	if validateRubric(item, "No rules", RubricResult{ID: "R01", Met: true, Quote: "All legal moves", Reason: "claimed"}) == nil {
		t.Fatal("fabricated judge quote accepted")
	}
	call := func(system, prompt string, out any, validate func() error) error {
		switch v := out.(type) {
		case *RubricResult:
			*v = RubricResult{ID: "R01", Met: true, Quote: "Legal moves", Reason: "mentioned"}
		case *evidenceReview:
			verdict := false
			*v = evidenceReview{Pass: &verdict, Reason: "Incomplete", Evidence: 1, Defect: "A mention is not a specification"}
		}
		return validate()
	}
	got, e := judgeCriterion(call, item, "Legal moves", 0)
	if e != nil || got.Met || !strings.Contains(got.Reason, "veto") {
		t.Fatalf("adversary failed %+v %v", got, e)
	}
}
func TestV15SelfImprovementEvidence(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Error = "contract parse failed"
	s.st.Phase = "blocked"
	s.st.Major.Metrics.Calls = 7
	s.st.Major.Metrics.Failures = 2
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/self-improvement", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "contract parse failed") || !strings.Contains(w.Body.String(), "Model calls=7") || !strings.Contains(w.Body.String(), "never weaken gates") {
		t.Fatal(w.Body.String())
	}
}
func TestV15NativeRunnerMissingAndBoundedOutput(t *testing.T) {
	c, _ := findCase("snake")
	_, e := runNative(context.Background(), "", NativeBenchmarkInput{Arm: "B", Case: c.ID}, "")
	if e == nil {
		t.Fatal("missing runner succeeded")
	}
	var b capBuffer
	b.Limit = 4
	if _, e = b.Write([]byte("12345")); e == nil {
		t.Fatal("unbounded runner output")
	}
	if os.Getenv("CRUCIBLE_RIMEFORGE_B_RUNNER") == "" { /*no live runner configured*/
	}
}

func TestV15GitHubSourceInspection(t *testing.T) {
	sha := strings.Repeat("a", 40)
	client := publicResearchClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/repos/demo/game/git/trees/main":
			return testResponse(200, fmt.Sprintf(`{"tree":[{"path":"vendor/board.go","type":"blob","size":10,"sha":%q},{"path":"src/board.go","type":"blob","size":80,"sha":%q}]}`, sha, sha)), nil
		case "/repos/demo/game/git/blobs/" + sha:
			return testResponse(200, fmt.Sprintf(`{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte("func applyLegalMove() {}")))), nil
		default:
			t.Errorf("unexpected source request %s", r.URL)
			return testResponse(404, ""), nil
		}
	}))
	src, e := githubSource(context.Background(), client, "demo/game", "main", "MIT", "board game")
	if e != nil || src == nil || !strings.Contains(src.Title, "src/board.go") || !strings.Contains(src.Excerpt, "applyLegalMove") || !strings.Contains(src.URL, sha) || src.License != "MIT" {
		t.Fatalf("bad code source %+v %v", src, e)
	}
}
func TestV15BenchmarkFullEngine(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		sys := p.Messages[0]["content"]
		content := ""
		switch {
		case strings.Contains(sys, "Traceability requirement extractor"):
			content = `{"requirements":[{"text":"Play tic-tac-toe","quote":"tic-tac-toe game"}]}`
		case strings.Contains(sys, "Traceability independent requirement adversary"):
			content = `{"requirements":[]}`
		case strings.Contains(sys, "Traceability source-grounded mapping"):
			content = `{"links":[{"requirement":"REQ-001","node":"N0001","kind":"implementation","quote":"Build a board engine"},{"requirement":"REQ-001","node":"N0001","kind":"test","quote":"Test terminal wins"}],"dependencies":[]}`
		case strings.Contains(sys, "Traceability independent coverage adversary"):
			content = `{"pass":true,"reason":"Mock implementation and test evidence present"}`
		case strings.Contains(sys, "Contract extractor"):
			content = `{"claims":[]}`
		case strings.Contains(sys, "adversary"):
			content = `{"conflicts":[]}`
		case strings.Contains(sys, "independent"):
			content = `{"verdict":"accept","rationale":"Mock review","expansions":[]}`
		default:
			content = `{"summary":"Build a board engine","difficulty":2,"findings":["Test terminal wins"],"complete":true}`
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": content}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "mock"
	s.st.Endpoint = mock.URL
	s.st.Provider = "ollama"
	p := defaultPolicy()
	p.BenchmarkSeconds = 20
	s.st.Major.Policy = &p
	w := postJSON(t, s.handler(), "/api/benchmark/start", map[string]string{"case": "tic-tac-toe", "arm": "D"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		run := s.st.Major.Benchmarks[0]
		nodes := len(s.st.Nodes)
		s.mu.Unlock()
		if run.Status != "running" {
			if run.Status != "complete" || !run.PlanningGatesPassed || run.Metrics.Calls < 7 || nodes != 0 || run.NodeCount != 1 {
				t.Fatalf("full engine test failed: %+v, main nodes %d", run, nodes)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("full engine benchmark did not finish")
}
