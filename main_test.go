package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEndpoint(t *testing.T) {
	for _, x := range []string{"ftp://example.com", "http://user:pass@example.com", "file:///tmp/x"} {
		if _, e := localEndpoint(x); e == nil {
			t.Fatalf("accepted unsafe URL: %s", x)
		}
	}
	for _, x := range []string{"http://127.0.0.1:11434", "http://localhost:1234/v1", "https://example.com", "http://192.168.1.5:1234"} {
		if _, e := localEndpoint(x); e != nil {
			t.Fatalf("rejected %q: %v", x, e)
		}
	}
}
func TestExtractJSON(t *testing.T) {
	var r planReply
	if e := extractJSON("```json\n{\"summary\":\"ok\",\"complete\":true}\n```", &r); e != nil || r.Summary != "ok" || !r.Complete {
		t.Fatalf("parse: %+v %v", r, e)
	}
}
func TestPlanningWithMockLocalModel(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.Error(w, "wrong path", 404)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": `{"summary":"Build 3x3 board","branches":[{"title":"Game rules","description":"win and draw cases"}],"findings":["test invalid moves"],"complete":true}`}})
	}))
	defer mock.Close()
	dir := t.TempDir()
	s := NewServer(filepath.Join(dir, "state.json"))
	s.st.Model = "test"
	s.st.Endpoint = mock.URL
	s.st.Topic = "tic tac toe"
	s.mu.Lock()
	s.newNodeLocked(Node{Title: "Pre-plan", Kind: "branch", Status: "queued"})
	s.st.Running = true
	s.mu.Unlock()
	if !s.step() {
		t.Fatal("step failed")
	}
	s.mu.Lock()
	if len(s.st.Nodes) != 2 || s.st.Nodes[0].Status != "complete" || s.st.Nodes[1].Parent != "N0001" {
		t.Fatalf("unexpected graph: %+v", s.st.Nodes)
	}
	s.mu.Unlock()
	restored := NewServer(filepath.Join(dir, "state.json"))
	if len(restored.st.Nodes) != 2 {
		t.Fatal("state persistence failed")
	}
	req := httptest.NewRequest("GET", "/api/state", nil)
	w := httptest.NewRecorder()
	restored.handler().ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Game rules") {
		t.Fatalf("state endpoint: %d %s", w.Code, w.Body.String())
	}
	_ = os.RemoveAll(dir)
}
func TestModelFailureDoesNotAdvance(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "test"
	s.st.Endpoint = "http://127.0.0.1:1"
	s.client.Timeout = 150 * time.Millisecond
	s.st.Nodes = []Node{{ID: "N0001", Title: "branch", Kind: "branch", Status: "queued"}}
	s.st.Running = true
	s.step()
	if s.st.Nodes[0].Status != "blocked" || s.st.Error == "" || s.st.Running {
		t.Fatal("model failure not surfaced")
	}
}

func TestOpenAIAuth(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-secret" {
			http.Error(w, "bad route or auth", 401)
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/config", strings.NewReader(`{"endpoint":"`+mock.URL+`","provider":"openai","model":"test","api_key":"test-secret","mode":"autonomous","threshold":4}`)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/test", strings.NewReader(`{}`)))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	b, _ := os.ReadFile(s.file)
	if strings.Contains(string(b), "test-secret") {
		t.Fatal("key persisted")
	}
	w = httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/state", nil))
	if strings.Contains(w.Body.String(), "test-secret") {
		t.Fatal("key leaked")
	}
}
func TestModelURLs(t *testing.T) {
	for _, x := range []struct{ base, provider, want string }{{"http://localhost:1234", "openai", "http://localhost:1234/v1/chat/completions"}, {"http://localhost:1234/v1", "openai", "http://localhost:1234/v1/chat/completions"}, {"http://localhost:1234/v1/chat/completions", "openai", "http://localhost:1234/v1/chat/completions"}, {"https://host/custom", "openai", "https://host/custom/chat/completions"}, {"http://localhost:11434/api", "ollama", "http://localhost:11434/api/chat"}} {
		if got := modelURL(x.base, x.provider); got != x.want {
			t.Errorf("%s != %s", got, x.want)
		}
	}
}

func TestStructuredAlternativesAndFindings(t *testing.T) {
	var out planReply
	err := extractJSON(`{"summary":"ok","decision":{"question":"storage?","severity":2,"alternatives":[{"name":"SQLite","reason":"local"},"JSON"]},"findings":[{"criterion":"recover state"}],"complete":true}`, &out)
	if err != nil || validateReply(out) != nil || len(out.Decision.Alternatives) != 2 || !strings.Contains(out.Decision.Alternatives[0], "local") || !strings.Contains(out.Findings[0], "recover state") {
		t.Fatalf("%+v %v", out, err)
	}
}
func TestRepairAndBoundedFailure(t *testing.T) {
	for _, recoverOK := range []bool{true, false} {
		t.Run(fmt.Sprint(recoverOK), func(t *testing.T) {
			calls := 0
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var payload struct {
					Messages []map[string]string `json:"messages"`
				}
				json.NewDecoder(r.Body).Decode(&payload)
				if calls > 1 && !strings.Contains(payload.Messages[1]["content"], "failed validation") {
					t.Error("missing repair feedback")
				}
				result := `{"summary":"bad","decision":{"question":"choice","severity":2,"alternatives":[42]},"complete":true}`
				if recoverOK && calls == 2 {
					result = `{"summary":"repaired","findings":["test"],"complete":true}`
				}
				json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": result}})
			}))
			defer mock.Close()
			s := NewServer(filepath.Join(t.TempDir(), "state.json"))
			s.st.Endpoint = mock.URL
			s.st.Model = "test"
			s.st.Running = true
			s.newNodeLocked(Node{Kind: "branch", Status: "queued"})
			s.step()
			if recoverOK {
				if calls != 2 || s.st.Nodes[0].Status != "complete" || s.st.Nodes[0].Attempts != 1 {
					t.Fatalf("calls %d state %+v", calls, s.st)
				}
			} else {
				if calls != 3 || s.st.Nodes[0].Status != "blocked" || s.st.Running || len(s.st.Nodes) != 1 {
					t.Fatalf("calls %d state %+v", calls, s.st)
				}
				s.requeueLocked()
				if s.st.Nodes[0].Status != "queued" {
					t.Fatal("not requeued")
				}
			}
		})
	}
}
func TestInterruptedRecovery(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s := NewServer(p)
	s.newNodeLocked(Node{Kind: "branch", Status: "working"})
	s.saveLocked()
	restored := NewServer(p)
	if restored.st.Nodes[0].Status != "queued" {
		t.Fatal("interrupted branch not recovered")
	}
}
