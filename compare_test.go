package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParallelComparison(t *testing.T) {
	var active, peak atomic.Int32
	gate := make(chan struct{})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); p < n && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		select {
		case <-gate:
		case <-time.After(4 * time.Second):
		}
		var p struct{ Messages []map[string]string }
		json.NewDecoder(r.Body).Decode(&p)
		system := p.Messages[0]["content"]
		v := "Validate all player moves before changing the board"
		if strings.Contains(system, "rubric evaluator") {
			v = `{"id":"R01","met":true,"quote":"Validate all player moves before changing the board","reason":"Checks moves"}`
		} else if strings.Contains(system, "adversarial verifier") {
			v = `{"pass":true,"reason":"explicit guard"}`
		} else if !strings.Contains(p.Messages[1]["content"], "my unique game") {
			t.Error("lost prompt")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": v}}}})
	}))
	defer mock.Close()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Endpoint = mock.URL
	s.st.Model = "mock"
	s.st.Provider = "openai"
	h := s.handler()
	start := func() int {
		return postJSON(t, h, "/api/benchmark/compare", map[string]string{"prompt": "my unique game", "checks": "Validate moves"}).Code
	}
	if start() != 200 {
		t.Fatal("start")
	}
	for i := 0; i < 200 && active.Load() < 3; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	d := s.st.Major.Benchmarks[3]
	s.mu.Unlock()
	if d.Stage != "queued" || start() != 409 {
		t.Error("queue or exclusion")
	}
	postJSON(t, h, "/api/benchmark/cancel", map[string]string{"id": d.ID})
	close(gate)
	for i := 0; i < 500; i++ {
		s.mu.Lock()
		busy := s.worker
		s.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if peak.Load() != 3 || s.worker || s.st.Major.Benchmarks[3].Status != "cancelled" {
		t.Fatal("concurrency or cancellation", peak.Load())
	}
	for i, b := range s.st.Major.Benchmarks[:3] {
		if !b.Judged || b.Score != 1 || int(b.Metrics.Calls) != []int{1, 1, 5}[i] {
			t.Error(b.Arm, b.Status, b.JudgeError, b.Score, b.Metrics.Calls)
		}
	}
}
func TestAllFourFinish(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		sys := p.Messages[0]["content"]
		content := ""
		switch {
		case strings.Contains(sys, "rubric evaluator"):
			content = `{"id":"R01","met":false,"reason":"Missing multiplayer"}`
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

	w := postJSON(t, s.handler(), "/api/benchmark/compare", map[string]string{"prompt": "Build a tic-tac-toe game", "checks": "Multiplayer"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for i := 0; i < 1000; i++ {
		s.mu.Lock()
		busy := s.worker
		s.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.st.Major.Benchmarks {
		if !b.Judged || b.Score != 0 || b.Status != "complete" {
			t.Error(b.Arm, b.Status, b.Error, b.JudgeError)
		}
	}
}
