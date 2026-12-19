package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

var modelSlots = make(chan struct{}, 3)

func localPath(ctx context.Context, b *Server, cfg modelConfig, prompt, arm string) (string, error) {
	ask := func(role, input string) (string, error) {
		if arm == "C" {
			input += b.prepText() + b.cachedEvidence()
			var err error
			input, err = fitPrompt(role, input, b.policy().ContextBytes)
			if err != nil {
				return "", err
			}
		}
		v, e := b.model(ctx, cfg.endpoint, cfg.model, cfg.provider, cfg.key, role, input)
		if e == nil && strings.TrimSpace(v) == "" {
			e = errors.New("empty model response")
		}
		return v, e
	}
	draft, e := ask("Create an implementation-ready plan. Map requirements to tasks, dependencies, interfaces, failure handling and concrete acceptance tests.", prompt)
	if e != nil || arm == "B" {
		return draft, e
	}
	input := "Request\n" + prompt + "\nDraft\n" + draft
	for _, role := range []string{"Architecture reviewer. Find contradictions in the dependency graph and interfaces.", "Adversarial tester. Find missing requirements, edge cases and weak tests."} {
		review, err := ask(role+" Give concise actionable findings. Cite the exact conflicting lines or missing behavior, demonstrate a failing input and expected result, and propose the smallest correction. Avoid speculative additions.", "Request\n"+prompt+"\nDraft\n"+draft)
		if err != nil {
			return draft, err
		}
		if b.policy().Research {
			b.issueEvidence(prompt, "", review)
		}
		input += "\nReview\n" + review
	}
	corrected, e := ask("Produce the corrected standalone implementation plan. Resolve valid criticisms and include the dependency graph and acceptance tests. Keep the draft platform and scope. Trace each acceptance scenario through the proposed interfaces.", input)
	if e != nil {
		return draft, e
	}
	final, e := ask("Consolidate into one canonical implementation plan. Apply every valid correction at its original definition and all callers. Remove obsolete snippets, patch notes and conflicting variants. Preserve requirements, dependency order, interfaces, failure handling and executable tests. Check initialization, state transitions and boundary cases against tests. Return only the final plan.", "Request\n"+prompt+"\nReviewed plan\n"+corrected)
	if e != nil {
		return corrected, e
	}
	return final, nil
}
func challenge(prompt, checks string) BenchmarkCase {
	for _, c := range benchmarkCases() {
		if prompt == c.Prompt && checks == "" {
			return c
		}
	}
	items := []string{}
	for _, line := range strings.Split(checks, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			items = append(items, t)
		}
	}
	if len(items) == 0 {
		items = []string{"Addresses the explicit requirements of this request: " + prompt, "Actionable steps ordered by dependencies", "Consistent interfaces and data flow", "Concrete failure handling and recovery", "Executable acceptance scenarios with expected outcomes"}
	}
	return BenchmarkCase{"custom-" + digestText(prompt + checks)[:12], "Custom", prompt, rubric(items...)}
}
func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Prompt, Checks string
		Arms           []string
	}
	if decode(r, &x) != nil || strings.TrimSpace(x.Prompt) == "" || len(x.Prompt) > 4096 || len(x.Checks) > 4096 || strings.Count(x.Checks, "\n") >= 16 {
		http.Error(w, "Enter a prompt and up to 16 checks (4096 bytes each field)", 400)
		return
	}
	if x.Arms == nil {
		x.Arms = []string{"A", "B", "C", "D"}
	}
	selected := map[string]bool{}
	for _, a := range x.Arms {
		if len(a) != 1 || !strings.Contains("ABCD", a) || selected[a] {
			http.Error(w, "Invalid or duplicate selection", 400)
			return
		}
		selected[a] = true
	}
	if len(selected) == 0 {
		http.Error(w, "Select at least one plan", 400)
		return
	}
	c := challenge(strings.TrimSpace(x.Prompt), strings.TrimSpace(x.Checks))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.worker || s.st.Running || s.st.Model == "" {
		http.Error(w, "Pause project planning and select a model first", 409)
		return
	}
	cfg := modelConfig{s.st.Endpoint, s.st.Model, s.st.Provider, s.apiKey}
	if s.benchmarkCancel == nil {
		s.benchmarkCancel = map[string]context.CancelFunc{}
	}
	var jobs []trial
	id := digestText(time.Now().String())[:16]
	for i, name := range []string{"Direct", "Structured", "Structured + two critics", "Full Crucible"} {
		if !selected[string("ABCD"[i])] {
			continue
		}
		v := s.newBenchmarkLocked(c, string("ABCD"[i]), name)
		v.Batch = id
		v.Challenge = &c
		v.Stage = "queued"
		v.Status = "queued"
		ctx, cancel := context.WithCancel(context.Background())
		s.benchmarkCancel[v.ID] = cancel
		jobs = append(jobs, trial{ctx, cancel, v})
		s.st.Major.Benchmarks = append(s.st.Major.Benchmarks, v)
	}
	s.activeComparison = id
	s.worker = true
	s.saveLocked()
	go s.runTrials(jobs, cfg)
	writeJSON(w, map[string]string{"batch": id})
}

type trial struct {
	ctx    context.Context
	cancel context.CancelFunc
	run    BenchmarkRun
}

func (s *Server) publish(v BenchmarkRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.benchmarkIndexLocked(v.ID); i >= 0 {
		s.st.Major.Benchmarks[i] = v
		s.saveLocked()
	}
}
func (s *Server) runTrials(jobs []trial, cfg modelConfig) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, j := range jobs {
			j.cancel()
			delete(s.benchmarkCancel, j.run.ID)
		}
		if len(s.benchmarkCancel) == 0 {
			s.activeComparison = ""
			s.worker = false
		}
		s.saveLocked()
	}()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 3)
	for i := range jobs {
		j := &jobs[i]
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := j.run
			timeout := time.Duration(v.Policy.BenchmarkSeconds) * time.Second
			if v.Stage != "awaiting review" {
				if j.ctx.Err() != nil {
					v.Stage = ""
					v.Status = "cancelled"
				} else {
					v.Status = "running"
					v.Stage = "running"
					s.publish(v)
					ctx, cancel := context.WithTimeout(j.ctx, timeout)
					v = s.generate(ctx, v, *v.Challenge, cfg, "")
					s.rememberRun(v)
					cancel()
					v.Stage = ""
					if (v.Status == "complete" || v.Status == "partial draft") && strings.TrimSpace(v.Artifact) != "" {
						v.Stage = "awaiting review"
					}
				}
				s.publish(v)
			}
			<-slots
			if v.Stage != "awaiting review" {
				return
			}
			if j.ctx.Err() != nil {
				v.Stage = ""
				v.Status = "cancelled"
				s.publish(v)
				return
			}
			v.Stage = "judging"
			s.publish(v)
			ctx, cancel := context.WithTimeout(j.ctx, timeout)
			defer cancel()
			v = s.evaluate(ctx, v, cfg, v.Policy)
			v.Stage = ""
			s.publish(v)
		}()
	}
	wg.Wait()
}

// A fresh ID isolates late cancellation, writes and cleanup from earlier attempts.
func (s *Server) retryTrial(w http.ResponseWriter, r *http.Request) {
	var x struct {
		ID    string
		Draft bool
	}
	if decode(r, &x) != nil || x.ID == "" {
		http.Error(w, "Missing run ID", 400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.benchmarkIndexLocked(x.ID)
	if i < 0 {
		http.Error(w, "Attempt already replaced or unavailable", 409)
		return
	}
	old := s.st.Major.Benchmarks[i]
	if old.Batch == "" || old.Challenge == nil || old.Stage != "" || s.st.Running || s.st.Model == "" || (s.worker && s.activeComparison != old.Batch) {
		http.Error(w, "Run unavailable or already active", 409)
		return
	}
	if old.Model != s.st.Model || old.Provider != s.st.Provider || old.EndpointDigest != digestText(s.st.Endpoint) {
		http.Error(w, "Restore the original model and endpoint or start a new comparison", 409)
		return
	}
	v := s.newBenchmarkLocked(*old.Challenge, old.Arm, old.Origin)
	v.Batch, v.Challenge, v.Policy = old.Batch, old.Challenge, old.Policy
	history := old.Previous
	old.Previous = nil
	v.Previous = append(history, old)
	v.Status, v.Stage = "queued", "queued"
	if x.Draft && (old.Arm != "D" || old.Status != "timed out" || old.Artifact == "" || old.ManualInterventions > 0) {
		http.Error(w, "No timed-out draft", 400)
		return
	}
	if x.Draft || (old.Status == "complete" || old.Status == "partial draft") && old.JudgeError != "" && old.Artifact != "" {
		v.Artifact, v.ArtifactDigest, v.Metrics, v.Milliseconds = old.Artifact, old.ArtifactDigest, old.Metrics, old.Milliseconds
		v.NodeCount, v.PlanningGatesPassed, v.ManualInterventions = old.NodeCount, old.PlanningGatesPassed, old.ManualInterventions
		v.Status, v.Stage = old.Status, "awaiting review"
		if x.Draft {
			v.Status = "partial draft"
		}
		v.Inputs, v.Research, v.PlanNodes, v.Trace, v.OpenConflicts = old.Inputs, old.Research, old.PlanNodes, old.Trace, old.OpenConflicts
		v.Rubric = old.Rubric
		v.JudgeError = old.JudgeError
		v.Score = old.Score
		v.StageMetrics, v.CallLimit, v.StopPhase, v.Error = old.StageMetrics, old.CallLimit, old.StopPhase, old.Error
	}
	if s.benchmarkCancel == nil {
		s.benchmarkCancel = map[string]context.CancelFunc{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.benchmarkCancel[v.ID] = cancel
	s.st.Major.Benchmarks[i] = v
	s.activeComparison = v.Batch
	s.worker = true
	s.saveLocked()
	go s.runTrials([]trial{{ctx, cancel, v}}, modelConfig{s.st.Endpoint, s.st.Model, s.st.Provider, s.apiKey})
	writeJSON(w, map[string]string{"id": v.ID})
}

func (s *Server) rememberRun(v BenchmarkRun) {
	s.mu.Lock()
	disabled := s.st.Routing.DisableMemory
	s.mu.Unlock()
	if !disabled {
		s.store.remember(v)
	}
}
