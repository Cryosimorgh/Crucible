package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Revision struct {
	ID         string `json:"id"`
	Node       string `json:"node"`
	Request    string `json:"request"`
	BaseDigest string `json:"base_digest"`
	Before     Node   `json:"before"`
	After      Node   `json:"after"`
	Review     string `json:"review"`
	Status     string `json:"status"`
	Time       string `json:"time"`
}

func (s *Server) proposeRevision(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Node    string `json:"node"`
		Request string `json:"request"`
	}
	if decode(r, &x) != nil || len(strings.TrimSpace(x.Request)) < 3 || len(x.Request) > 6000 {
		http.Error(w, "revision request must be 3–6000 characters", 400)
		return
	}
	s.mu.Lock()
	i := s.indexLocked(x.Node)
	if i < 0 || s.st.Nodes[i].Kind != "branch" {
		s.mu.Unlock()
		http.Error(w, "select a branch; use decision approval for forks", 400)
		return
	}
	if s.worker || s.st.Running || s.st.Model == "" {
		s.mu.Unlock()
		http.Error(w, "pause planning and configure a model first", 409)
		return
	}
	before := s.st.Nodes[i]
	if before.Status != "complete" && before.Status != "review" && before.Status != "blocked" {
		s.mu.Unlock()
		http.Error(w, "select an existing specified branch", 409)
		return
	}
	base := specDigest(s.st.Nodes)
	topic := s.st.Topic
	cfg := modelConfig{s.st.Endpoint, s.st.Model, s.st.Provider, s.apiKey}
	s.worker = true
	s.mu.Unlock()
	defer s.releaseWorker()
	var out struct {
		Description string   `json:"description"`
		Findings    []string `json:"findings"`
	}
	prompt := fmt.Sprintf("Propose a replacement specification for ONLY node %s. Preserve all existing requirements, acceptance tests and decisions unless the user's explicit request changes them. Do not add unrelated scope. Return {description:string,findings:[string]}. Original project: %s\nUser change request: %s\nOriginal node:\n%s", before.ID, topic, x.Request, specText(before)) + s.contextFor(before.ID) + s.researchFor(topic, before.ID, before.Title, "revision", false)
	e := s.structured(cfg, "Revision planner. Return only JSON.", prompt, &out, func() error {
		if strings.TrimSpace(out.Description) == "" || len(out.Findings) == 0 {
			return errors.New("replacement specification and findings required")
		}
		for _, f := range out.Findings {
			if strings.TrimSpace(f) == "" {
				return errors.New("empty finding")
			}
		}
		return nil
	}, nil)
	if e != nil {
		http.Error(w, safeDiagnostic(e, cfg.key), 502)
		return
	}
	after := before
	after.Description = out.Description
	after.Findings = append([]string(nil), out.Findings...)
	after.Status = "complete"
	after.Reviewed = false
	after.Proposals = nil
	var review TraceReview
	e = s.structured(cfg, "Revision independent preservation adversary. Return only JSON.", fmt.Sprintf("Compare original and proposed node with the user's requested change. Reject lost requirements/tests, unrelated changes or new contradictions. Return {pass:boolean,reason:string}. Original project: %s\nRequested change: %s\nBefore:\n%s\nAfter:\n%s", topic, x.Request, specText(before), specText(after)), &review, func() error {
		if strings.TrimSpace(review.Reason) == "" {
			return errors.New("missing review reason")
		}
		return nil
	}, nil)
	if e != nil {
		http.Error(w, safeDiagnostic(e, cfg.key), 502)
		return
	}
	status := "proposed"
	if !review.Pass {
		status = "rejected by reviewer"
	}
	rev := Revision{ID: "V" + digestText(base + x.Node + x.Request + time.Now().String())[:16], Node: x.Node, Request: x.Request, BaseDigest: base, Before: before, After: after, Review: review.Reason, Status: status, Time: time.Now().UTC().Format(time.RFC3339)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if specDigest(s.st.Nodes) != base {
		http.Error(w, "plan changed; retry revision", 409)
		return
	}
	s.st.Major.Revisions = append(s.st.Major.Revisions, rev)
	s.eventLocked("Revision "+status, x.Node)
	s.saveLocked()
	writeJSON(w, rev)
}
func (s *Server) decideRevision(w http.ResponseWriter, r *http.Request) {
	var x struct {
		ID     string `json:"id"`
		Accept bool   `json:"accept"`
	}
	if decode(r, &x) != nil {
		http.Error(w, "invalid revision request", 400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.worker || s.st.Running {
		http.Error(w, "pause planning before revising", 409)
		return
	}
	for i := range s.st.Major.Revisions {
		rev := &s.st.Major.Revisions[i]
		if rev.ID != x.ID {
			continue
		}
		if rev.Status != "proposed" {
			http.Error(w, "revision not eligible for approval", 409)
			return
		}
		if !x.Accept {
			rev.Status = "rejected"
			s.saveLocked()
			writeJSON(w, rev)
			return
		}
		if rev.BaseDigest != specDigest(s.st.Nodes) {
			http.Error(w, "stale revision: plan has changed; generate a new proposal", 409)
			return
		}
		idx := s.indexLocked(rev.Node)
		if idx < 0 {
			http.Error(w, "node no longer exists", 409)
			return
		}
		// Keep the old spec in both revision history and reconciliation history.
		s.st.Nodes[idx] = rev.After
		history := append([]RepairRecord(nil), s.st.Reconciliation.History...)
		history = append(history, RepairRecord{rev.Before, "User approved revision " + rev.ID})
		s.st.Reconciliation = Reconciliation{History: history}
		s.st.Major.Trace = TraceReport{}
		s.st.Layer = rev.After.Depth
		s.st.Error = ""
		s.st.Phase = "revision pending validation"
		rev.Status = "accepted"
		s.eventLocked("Revision accepted; council and full contract revalidation required", rev.Node)
		s.saveLocked()
		writeJSON(w, rev)
		return
	}
	http.Error(w, "revision not found", 404)
}
