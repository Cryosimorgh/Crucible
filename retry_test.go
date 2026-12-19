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

func waitTrial(t *testing.T, s *Server, ready func([]BenchmarkRun, bool) bool) {
	t.Helper()
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		s.mu.Lock()
		ok := ready(s.st.Major.Benchmarks, s.worker)
		s.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("trial did not reach expected state")
}
func TestRetryDuringComparison(t *testing.T) {
	var direct, structured atomic.Int32
	held := make(chan struct{})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Messages []map[string]string `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&p)
		system := p.Messages[0]["content"]
		output := "snake"
		switch {
		case strings.Contains(system, "rubric evaluator"):
			output = `{"id":"R01","met":false,"reason":"missing tests"}`
		case strings.Contains(system, "software planning assistant"):
			direct.Add(1)
			<-held
		case strings.Contains(system, "Create an implementation-ready plan"):
			if structured.Add(1) <= 3 {
				http.Error(w, "queue wait expired", 429)
				return
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": output}})
	}))
	defer mock.Close()
	defer func() {
		select {
		case <-held:
		default:
			close(held)
		}
	}()
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "mock"
	s.st.Provider = "ollama"
	s.st.Endpoint = mock.URL
	h := s.handler()
	start := func(a []string) int {
		return postJSON(t, h, "/api/benchmark/compare", map[string]any{"arms": a, "prompt": "snake", "checks": "tests"}).Code
	}
	if start([]string{}) != 400 || start([]string{"X"}) != 400 || start([]string{"A", "A"}) != 400 || start([]string{"A", "C"}) != 200 {
		t.Fatal("selection")
	}
	waitTrial(t, s, func(b []BenchmarkRun, busy bool) bool {
		return len(b) == 2 && b[1].Arm == "C" && strings.Contains(b[1].Error, "429") && b[0].Stage == "running"
	})
	s.mu.Lock()
	id := s.st.Major.Benchmarks[1].ID
	s.mu.Unlock()
	retry := func() int { return postJSON(t, h, "/api/benchmark/retry", map[string]string{"id": id}).Code }
	if retry() != 200 || retry() != 409 {
		t.Fatal("retry or duplicate")
	}
	waitTrial(t, s, func(b []BenchmarkRun, busy bool) bool {
		return busy && b[1].Judged && len(b[1].Previous) == 1 && b[1].Previous[0].ID == id
	})
	if direct.Load() != 1 || structured.Load() != 4 || start([]string{"A"}) != 409 {
		t.Fatal("sibling or worker changed")
	}
	close(held)
	waitTrial(t, s, func(b []BenchmarkRun, busy bool) bool { return !busy && b[0].Judged && b[1].Judged })
	s.mu.Lock()
	last := &s.st.Major.Benchmarks[1]
	id = last.ID
	last.JudgeError = "interrupted"
	last.Judged = false
	s.mu.Unlock()
	if retry() != 200 {
		t.Fatal("review retry")
	}
	waitTrial(t, s, func(b []BenchmarkRun, busy bool) bool { return !busy && b[1].Judged && len(b[1].Previous) == 2 })
	if structured.Load() != 4 {
		t.Fatal("regenerated plan")
	}
	if start([]string{"B"}) != 200 {
		t.Fatal("single selection")
	}
	waitTrial(t, s, func(b []BenchmarkRun, busy bool) bool { return !busy && len(b) == 3 && b[2].Arm == "B" && b[2].Judged })
}
