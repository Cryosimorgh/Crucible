package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// The old graph and reconciliation formats stay compatible with v0.14.
// All v0.15 data is additive and can be inspected independently.
type PlanningPolicy struct {
	Research         bool   `json:"research"`
	SearchURL        string `json:"search_url,omitempty"` // optional trusted SearXNG JSON endpoint
	Trace            bool   `json:"trace"`
	ContextBytes     int    `json:"context_bytes"` // conservative input estimate, 0 = provider-managed
	Mode             string `json:"mode"`
	Threshold        int    `json:"threshold"`
	BenchmarkSeconds int    `json:"benchmark_seconds"`
}

func defaultPolicy() PlanningPolicy {
	return PlanningPolicy{Trace: true, Mode: "autonomous", Threshold: 4, BenchmarkSeconds: 1800}
}
func checkPolicy(p PlanningPolicy) error {
	if p.Mode != "autonomous" && p.Mode != "supervised" {
		return errors.New("invalid planning mode")
	}
	if p.Threshold < 0 || p.Threshold > 4 || p.ContextBytes < 0 || (p.ContextBytes > 0 && p.ContextBytes < 4096) || p.ContextBytes > 4000000 || p.BenchmarkSeconds < 10 || p.BenchmarkSeconds > 86400 {
		return errors.New("invalid policy: context bytes 0 or 4096–4000000, benchmark seconds 10–86400, severity 0–4")
	}
	if p.SearchURL != "" {
		u, e := url.Parse(p.SearchURL)
		if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("SearXNG URL must be an HTTP(S) endpoint without credentials")
		}
	}
	return nil
}

type ModelMetrics struct {
	Calls            int   `json:"calls"`
	Failures         int   `json:"failures"`
	Milliseconds     int64 `json:"milliseconds"`
	InputBytes       int64 `json:"input_bytes"`
	OutputBytes      int64 `json:"output_bytes"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	UsageCalls       int   `json:"usage_calls"`
}

func (m *ModelMetrics) add(x ModelMetrics) {
	m.Calls += x.Calls
	m.Failures += x.Failures
	m.Milliseconds += x.Milliseconds
	m.InputBytes += x.InputBytes
	m.OutputBytes += x.OutputBytes
	m.PromptTokens += x.PromptTokens
	m.CompletionTokens += x.CompletionTokens
	m.UsageCalls += x.UsageCalls
}

type MajorState struct {
	Policy       *PlanningPolicy         `json:"policy_override,omitempty"`
	Research     []ResearchRun           `json:"research_runs,omitempty"`
	Trace        TraceReport             `json:"traceability"`
	Revisions    []Revision              `json:"revisions,omitempty"`
	Benchmarks   []BenchmarkRun          `json:"benchmarks,omitempty"`
	Metrics      ModelMetrics            `json:"metrics"`
	StageMetrics map[string]ModelMetrics `json:"stage_metrics,omitempty"`
}

func (s *Server) policyLocked() PlanningPolicy {
	if s.st.Major.Policy != nil {
		return *s.st.Major.Policy
	}
	if s.globalPolicy != nil {
		if p := s.globalPolicy.Load(); p != nil {
			return *p
		}
	}
	// Directly constructed legacy servers retain their behavior; manager installs global policy.
	p := defaultPolicy()
	p.Trace = false
	p.Mode = s.st.Mode
	p.Threshold = s.st.Threshold
	return p
}
func (s *Server) policy() PlanningPolicy { s.mu.Lock(); defer s.mu.Unlock(); return s.policyLocked() }
func (s *Server) syncPolicyLocked() {
	p := s.policyLocked()
	s.st.Mode = p.Mode
	s.st.Threshold = p.Threshold
}
func (s *Server) ctx() (context.Context, context.CancelFunc) {
	base := s.runContext
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(base, 300*time.Second)
}
func digestText(t string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(t))) }
func atomicJSON(path string, value any) error {
	b, e := json.MarshalIndent(value, "", "  ")
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmp := path + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, path)
}
func modelStage(system string) string {
	t := strings.ToLower(system)
	switch {
	case strings.Contains(t, "benchmark"):
		return "benchmark"
	case strings.Contains(t, "traceability"):
		return "traceability"
	case strings.Contains(t, "revision"):
		return "revision"
	case strings.Contains(t, "rethink"):
		return "rethink"
	case strings.Contains(t, "repair") || strings.Contains(t, "resolution"):
		return "repair"
	case strings.Contains(t, "contract") || strings.Contains(t, "compatibility"):
		return "reconciliation"
	case strings.Contains(t, "independent"):
		return "council"
	case strings.Contains(t, "planning agent"):
		return "planning"
	default:
		return "other"
	}
}
func (s *Server) recordModel(system string, m ModelMetrics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.Major.Metrics.add(m)
	if s.st.Major.StageMetrics == nil {
		s.st.Major.StageMetrics = map[string]ModelMetrics{}
	}
	k := modelStage(system)
	v := s.st.Major.StageMetrics[k]
	v.add(m)
	s.st.Major.StageMetrics[k] = v
}
func (s *Server) advancedRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /resources", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, resourcesPage)
	})
	m.HandleFunc("GET /api/resources", s.resources)
	m.HandleFunc("POST /api/resources", s.resources)
	m.HandleFunc("GET /graph", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, graphPage)
	})
	m.HandleFunc("GET /api/graph", s.graphData)
	m.HandleFunc("GET /tools", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, toolsPage)
	})
	m.HandleFunc("GET /api/advanced", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, map[string]any{"policy": s.policyLocked(), "inherited": s.st.Major.Policy == nil, "data": s.st.Major, "digest": specDigest(s.st.Nodes), "busy": s.worker || s.st.Running})
	})
	m.HandleFunc("POST /api/policy", func(w http.ResponseWriter, r *http.Request) {
		var x struct {
			Inherit bool           `json:"inherit"`
			Policy  PlanningPolicy `json:"policy"`
		}
		if decode(r, &x) != nil || (!x.Inherit && checkPolicy(x.Policy) != nil) {
			http.Error(w, "invalid policy", 400)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.worker || s.st.Running {
			http.Error(w, "pause before changing policy", 409)
			return
		}
		if x.Inherit {
			s.st.Major.Policy = nil
		} else {
			s.st.Major.Policy = &x.Policy
		}
		s.syncPolicyLocked()
		s.saveLocked()
		writeJSON(w, s.policyLocked())
	})
	m.HandleFunc("POST /api/research", s.manualResearch)
	m.HandleFunc("POST /api/trace", s.manualTrace)
	m.HandleFunc("GET /api/implementation", s.implementationHandoff)
	m.HandleFunc("POST /api/revision/propose", s.proposeRevision)
	m.HandleFunc("POST /api/revision/decide", s.decideRevision)
	m.HandleFunc("GET /api/benchmark/cases", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, benchmarkCases()) })
	m.HandleFunc("GET /api/benchmark/export", s.exportComparison)
	m.HandleFunc("POST /api/benchmark/compare", s.compare)
	m.HandleFunc("POST /api/benchmark/retry", s.retryTrial)
	m.HandleFunc("POST /api/benchmark/start", s.startBenchmark)
	m.HandleFunc("POST /api/benchmark/import", s.importBenchmark)
	m.HandleFunc("POST /api/benchmark/cancel", s.cancelBenchmark)
	m.HandleFunc("POST /api/benchmark/judge", s.judgeBenchmark)
	m.HandleFunc("POST /api/benchmark/implementation", s.importImplementation)
	m.HandleFunc("GET /api/self-improvement", s.selfImprovement)
}
func (m *ProjectManager) initGlobalPolicy() {
	p := defaultPolicy()
	path := filepath.Join(m.root, "policy.json")
	if b, e := os.ReadFile(path); e == nil {
		var q PlanningPolicy
		if json.Unmarshal(b, &q) == nil && checkPolicy(q) == nil {
			p = q
		}
	}
	m.policy = &atomic.Pointer[PlanningPolicy]{}
	m.policy.Store(&p)
	for _, s := range m.projects {
		s.globalPolicy = m.policy
		if s.st.Major.Policy == nil && (s.st.Mode != p.Mode || s.st.Threshold != p.Threshold) {
			old := p
			old.Mode = s.st.Mode
			old.Threshold = s.st.Threshold
			if checkPolicy(old) == nil {
				s.st.Major.Policy = &old
			}
		}
		for i := range s.st.Major.Benchmarks {
			if v := s.st.Major.Benchmarks[i]; v.Status == "running" || v.Stage == "queued" || v.Stage == "judging" || v.Stage == "awaiting review" {
				s.st.Major.Benchmarks[i].Stage = ""
				s.st.Major.Benchmarks[i].Status = "interrupted"
			}
		}
	}
}
func (m *ProjectManager) policyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /policy", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, globalPolicyPage)
	})
	mux.HandleFunc("GET /api/policy", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, m.policy.Load()) })
	mux.HandleFunc("POST /api/policy", func(w http.ResponseWriter, r *http.Request) {
		var p PlanningPolicy
		if decode(r, &p) != nil {
			http.Error(w, "invalid JSON", 400)
			return
		}
		if e := checkPolicy(p); e != nil {
			http.Error(w, e.Error(), 400)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if e := atomicJSON(filepath.Join(m.root, "policy.json"), p); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		m.policy.Store(&p)
		writeJSON(w, p)
	})
}

// Snapshot only necessary diagnostics, not secrets or raw proprietary source.
func (s *Server) selfImprovement(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prompt := improvementPrompt(s.st)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, prompt)
}
func improvementPrompt(st State) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Plan improvements to Crucible itself. Inspect the current source and tests before proposing edits. Preserve all planning and validation capabilities. Use an independently frozen benchmark and compare to a raw model baseline; never weaken gates or modify the running executable.\nObserved diagnostics from a real saved project: phase=%s, nodes=%d, layer=%d, error=%s, conflicts=%d, review coverage=%d/%d, repair round=%d.\nModel calls=%d; failures=%d; elapsed model milliseconds=%d.\n", st.Phase, len(st.Nodes), st.Layer, boundedText(st.Error, 600), len(st.Reconciliation.Conflicts), len(st.Reconciliation.Reviews), st.Reconciliation.ReviewTotal, st.Reconciliation.Round, st.Major.Metrics.Calls, st.Major.Metrics.Failures, st.Major.Metrics.Milliseconds)
	for _, v := range st.Major.Benchmarks {
		fmt.Fprintf(&b, "Benchmark %s/%s: %s, %d ms, grounded rubric %d/%d.\n", v.Case, v.Arm, v.Status, v.Milliseconds, v.Score, len(v.Rubric))
	}
	b.WriteString("Research existing open-source planning, graph validation and local model context-management techniques. Identify root causes, prioritize measured gains, design regression and efficacy tests, produce a reviewed handoff for a separate coding agent. No autonomous source modifications.")
	return b.String()
}
