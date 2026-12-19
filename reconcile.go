package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
)

// A claim is an explicit interface obligation, not a reviewer opinion.
type Claim struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Quote string `json:"quote"`
}
type Conflict struct {
	Key    string   `json:"key"`
	Nodes  []string `json:"nodes"`
	Reason string   `json:"reason"`
}
type Reconciliation struct {
	Digest       string                `json:"digest"`
	Claims       map[string][]Claim    `json:"claims"`
	Conflicts    []Conflict            `json:"conflicts"`
	Round        int                   `json:"round"`
	Passed       bool                  `json:"passed"`
	History      []RepairRecord        `json:"history"`
	Reviews      map[string][]Conflict `json:"reviews,omitempty"`
	ReviewTotal  int                   `json:"review_total,omitempty"`
	ReviewBudget int                   `json:"review_budget,omitempty"`
	RepairWork   *RepairWork           `json:"repair_work,omitempty"`
}
type RepairRecord struct {
	Before Node   `json:"before"`
	Reason string `json:"reason"`
}
type validationExhausted struct{ err error }

func (e validationExhausted) Error() string { return e.err.Error() }

type repairReply struct {
	Patches []struct {
		ID          string   `json:"id"`
		Description string   `json:"description"`
		Findings    []string `json:"findings"`
	} `json:"patches"`
}

func specText(n Node) string {
	var f []string
	for _, x := range n.Findings {
		if !isCouncilFinding(x) {
			f = append(f, x)
		}
	}
	return n.Title + "\n" + n.Description + "\n" + n.Choice + "\n" + strings.Join(f, "\n")
}
func specDigest(nodes []Node) string {
	h := sha256.New()
	for _, n := range nodes {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", n.ID, n.Status, specText(n))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
func claimConflicts(claims map[string][]Claim) []Conflict {
	type ref struct{ id, value string }
	groups := map[string][]ref{}
	var out []Conflict
	for id, cs := range claims {
		for _, c := range cs {
			k := normalized(c.Key)
			groups[k] = append(groups[k], ref{id, normalized(c.Value)})
		}
	}
	for k, rs := range groups {
		vals := map[string]bool{}
		ids := map[string]bool{}
		var ns []string
		for _, r := range rs {
			vals[r.value] = true
			if !ids[r.id] {
				ids[r.id] = true
				ns = append(ns, r.id)
			}
		}
		if len(vals) > 1 {
			out = append(out, Conflict{k, ns, "Different explicit values for the same contract key"})
		}
	}
	return out
}

// Partition exact evidence without truncation; compare every pair of partitions,
// including each partition with itself. This covers differently named cross-block contracts.
func contractBlocks(claims map[string][]Claim, budget int) ([]map[string][]Claim, error) {
	packed, _ := json.Marshal(claims)
	if len(packed) <= budget {
		return []map[string][]Claim{claims}, nil
	}
	ids := make([]string, 0, len(claims))
	for id := range claims {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var blocks []map[string][]Claim
	cur := map[string][]Claim{}
	add := func(id string, c []Claim) error {
		old, exists := cur[id]
		cur[id] = append(append([]Claim(nil), old...), c...)
		b, _ := json.Marshal(cur)
		if len(b) <= budget/2 {
			return nil
		}
		if exists {
			cur[id] = old
		} else {
			delete(cur, id)
		}
		if len(cur) > 0 {
			blocks = append(blocks, cur)
		}
		cur = map[string][]Claim{id: c}
		b, _ = json.Marshal(cur)
		if len(b) > budget/2 {
			return fmt.Errorf("single contract evidence exceeds review batch budget in %s", id)
		}
		return nil
	}
	for _, id := range ids {
		cs := claims[id]
		if len(cs) == 0 {
			if e := add(id, nil); e != nil {
				return nil, e
			}
		}
		for _, c := range cs {
			if e := add(id, []Claim{c}); e != nil {
				return nil, e
			}
		}
	}
	if len(cur) > 0 {
		blocks = append(blocks, cur)
	}
	return blocks, nil
}
func combineBlocks(a, b map[string][]Claim) map[string][]Claim {
	out := map[string][]Claim{}
	for id, cs := range a {
		out[id] = append([]Claim(nil), cs...)
	}
	for id, cs := range b {
		out[id] = append(out[id], cs...)
	}
	return out
}
func (s *Server) reconcileLocked() bool {
	// Called at final layer barrier with mutex held. All mutations happen under lock.
	nodes := append([]Node(nil), s.st.Nodes...)
	digest := specDigest(nodes)
	a := s.st.Reconciliation
	// Clone persisted collections before releasing the lock.
	snapshot, _ := json.Marshal(a)
	a = Reconciliation{}
	_ = json.Unmarshal(snapshot, &a)
	if a.Digest != digest {
		a.Digest = digest
		a.RepairWork = nil
		a.Claims = map[string][]Claim{}
		a.Conflicts = nil
		a.Reviews = nil
		a.ReviewTotal = 0
		a.Passed = false
	}
	if a.Claims == nil {
		a.Claims = map[string][]Claim{}
	}
	if a.Passed {
		if s.policyLocked().Trace && (!s.st.Major.Trace.Done || s.st.Major.Trace.Digest != traceDigest(s.st.Topic, s.st.Nodes)) {
			return s.traceStepLocked()
		}
		s.st.Phase = "reviewed draft"
		s.st.Running = false
		s.saveLocked()
		s.mu.Unlock()
		return false
	}
	s.st.Phase = "contract reconciliation"
	s.saveLocked()
	topic, endpoint, model, provider, key := s.st.Topic, s.st.Endpoint, s.st.Model, s.st.Provider, s.apiKey
	s.mu.Unlock()
	call := func(system, prompt string, v any, validate func() error) error {
		return s.structured(modelConfig{endpoint, model, provider, key}, system, prompt, v, validate, func(attempt int, err error) bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.eventLocked(fmt.Sprintf("Reconciliation validation retry %d/3: %s", attempt, safeDiagnostic(err, key)), "")
			s.saveLocked()
			return true
		})
	}
	finish := func(err error) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.st.Reconciliation = a
		if err == nil {
			s.st.Error = ""
		}
		if err != nil {
			s.st.Phase = "blocked: contract reconciliation"
			s.st.Error = strings.ReplaceAll(err.Error(), keyOrDummy(key), "[redacted]")
			s.st.Running = false
		}
		s.saveLocked()
		return err == nil
	}
	// Resume an existing repair transaction directly. Its own checkpointed
	// validation covers the complete staged graph; do not replay the old matrix.
	if a.RepairWork != nil && a.RepairWork.Digest == digest {
		return s.repairPartitioned(nodes, digest, a, editableTargets(a.Conflicts, nodes), topic, call, key)
	}
	// Extract one node per step, preserving checkpoints and short model contexts.
	for _, n := range nodes {
		if _, ok := a.Claims[n.ID]; ok {
			continue
		}
		extract := func(candidate Node) ([]Claim, error) { return extractNodeClaims(call, candidate) }
		claims, err := extract(n)
		original := n
		initialErr := err
		rethinks := 0
		// Rethink the affected specification, not the entire project. Never publish an
		// unvalidated replacement. A false attribution alone does not justify changing scope.
		for attempt := 1; err != nil && attempt <= 2; attempt++ {
			var exhausted validationExhausted
			if !errors.As(err, &exhausted) || n.Kind != "branch" {
				break
			}
			rethinks++
			s.mu.Lock()
			s.eventLocked(fmt.Sprintf("Rethinking node %s (%d/2): %s", n.ID, attempt, strings.ReplaceAll(err.Error(), keyOrDummy(key), "[redacted]")), n.ID)
			s.st.Phase = "contract reconciliation: node rethink"
			s.saveLocked()
			s.mu.Unlock()
			var p struct {
				Description string   `json:"description"`
				Findings    []string `json:"findings"`
			}
			reason := err.Error()
			err = call("Targeted node rethink planner. Return only JSON.", "Reconsider ONLY this node after repeated contract extraction failure. Determine whether the issue is false attribution or an unclear specification. Do not insert unrelated project requirements or fabricate evidence simply to satisfy the rejected claim. Preserve scope, all obligations and acceptance tests. Clarify explicit interfaces if necessary; if the original is sound, return it unchanged. Return complete {\"description\":\"...\",\"findings\":[\"...\"]}.\nProject: "+topic+"\nFailure: "+reason+"\nOriginal node:\n"+specText(original), &p, func() error {
				if strings.TrimSpace(p.Description) == "" || len(p.Findings) == 0 {
					return fmt.Errorf("incomplete rethink for %s", n.ID)
				}
				return nil
			})
			if err != nil {
				continue
			}
			candidate := original
			candidate.Description = p.Description
			candidate.Findings = p.Findings
			var verdict struct {
				Accept *bool  `json:"accept"`
				Reason string `json:"reason"`
			}
			err = call("Independent node rethink preservation adversary. Return only JSON.", "Reject lost requirements, tests, scope changes or invented obligations. Compare the original and proposed node. A false attribution should not become a new requirement. Return {\"accept\":true or false,\"reason\":\"...\"}.\nOriginal:\n"+specText(original)+"\nProposed:\n"+specText(candidate), &verdict, func() error {
				if verdict.Accept == nil || strings.TrimSpace(verdict.Reason) == "" {
					return fmt.Errorf("missing rethink review verdict")
				}
				return nil
			})
			if err != nil {
				continue
			}
			if !*verdict.Accept {
				err = validationExhausted{fmt.Errorf("node rethink rejected: %s", verdict.Reason)}
				continue
			}
			claims, err = extract(candidate)
			if err == nil && len(claims) == 0 {
				err = validationExhausted{fmt.Errorf("rethought node %s returned no contracts; cannot establish recovery", n.ID)}
				continue
			}
			if err == nil {
				n = candidate
			}
		}
		if err != nil {
			if rethinks > 0 {
				return finish(fmt.Errorf("node %s recovery failed after %d rethink(s): initial: %v; last: %w", n.ID, rethinks, initialErr, err))
			}
			return finish(err)
		}
		if specText(n) != specText(original) {
			s.mu.Lock()
			if specDigest(s.st.Nodes) != digest {
				s.mu.Unlock()
				return finish(fmt.Errorf("plan changed during node rethink"))
			}
			i := s.indexLocked(n.ID)
			a.History = append(a.History, RepairRecord{original, "Contract extraction recovery: targeted node rethink"})
			s.st.Nodes[i] = n
			// Only this node changed; other exact source quotations remain valid.
			a.Digest = specDigest(s.st.Nodes)
			a.Passed = false
			a.Conflicts = nil
			a.Reviews = nil
			a.ReviewTotal = 0
			s.eventLocked("Node rethink validated and committed", n.ID)
			a.Claims[n.ID] = claims
			s.st.Reconciliation = a
			s.st.Error = ""
			s.st.Phase = "contract reconciliation"
			s.saveLocked()
			s.mu.Unlock()
			return true
		}

		a.Claims[n.ID] = claims
		s.mu.Lock()
		s.eventLocked(fmt.Sprintf("Extracted %d contract claims", len(claims)), n.ID)
		s.mu.Unlock()
		return finish(nil)
	}
	a.Conflicts = claimConflicts(a.Claims)
	// Exact-key comparison is global; semantic review is exhaustive over block pairs.
	packed, _ := json.Marshal(a.Claims)
	budget := 12000
	if s.comparison {
		budget = 24000
		if cap := s.policy().ContextBytes; cap > 0 {
			budget = min(budget, max(2048, cap-2048-len(topic)))
		}
	}
	if n, e := strconv.Atoi(os.Getenv("CRUCIBLE_REVIEW_BYTES")); e == nil && n >= 2048 && n <= 30000 {
		budget = n
	}
	if a.ReviewBudget > 0 && a.ReviewBudget < budget {
		budget = a.ReviewBudget
	}
	blocks, err := contractBlocks(a.Claims, budget)
	if err != nil {
		return finish(err)
	}
	roles := []string{"interface compatibility adversary", "integration and acceptance-test adversary"}
	a.ReviewTotal = len(roles) * len(blocks) * (len(blocks) + 1) / 2
	// Each cross-block review already contains all claims of both blocks.
	omitSelf := s.comparison && len(blocks) > 1
	if omitSelf {
		a.ReviewTotal -= len(roles) * len(blocks)
	}
	if a.Reviews == nil {
		a.Reviews = map[string][]Conflict{}
	}
	matrixDigest := sha256.Sum256([]byte(fmt.Sprintf("pairwise-v1/%d/%s/%s", budget, topic, packed)))
	// Discard reviews created under another budget or matrix.
	prefix := fmt.Sprintf("%x/", matrixDigest)
	for id := range a.Reviews {
		if !strings.HasPrefix(id, prefix) {
			delete(a.Reviews, id)
		}
	}
	for i := range blocks {
		for j := i; j < len(blocks); j++ {
			if omitSelf && i == j {
				continue
			}
			batch := blocks[i]
			if i != j {
				batch = combineBlocks(batch, blocks[j])
			}
			for _, role := range roles {
				reviewID := fmt.Sprintf("%x/%d/%d/%s", matrixDigest, i, j, role)
				if prior, ok := a.Reviews[reviewID]; ok {
					a.Conflicts = append(a.Conflicts, prior...)
					continue
				}
				conflicts, err := reviewContractBatch(call, role, topic, batch)
				if contextFailure(err) && budget > 2048 {
					a.ReviewBudget = max(2048, budget/2)
					a.Reviews = nil
					a.ReviewTotal = 0
					a.Conflicts = nil
					s.mu.Lock()
					s.eventLocked(fmt.Sprintf("Provider context limit: reducing review budget to %d bytes", a.ReviewBudget), "")
					s.mu.Unlock()
					return finish(nil)
				}
				if err != nil {
					return finish(err)
				}
				a.Reviews[reviewID] = conflicts
				a.Conflicts = append(a.Conflicts, conflicts...)
				s.mu.Lock()
				checkpoint, _ := json.Marshal(a)
				s.st.Reconciliation = Reconciliation{}
				_ = json.Unmarshal(checkpoint, &s.st.Reconciliation)
				s.eventLocked(fmt.Sprintf("Contract review coverage: %d/%d batch reviews", len(a.Reviews), a.ReviewTotal), "")
				s.saveLocked()
				s.mu.Unlock()
				return true // one review per step; pause and resume at a durable boundary
			}
		}
	}
	// Remove duplicate findings from overlapping review windows.
	seenConflicts := map[string]bool{}
	unique := []Conflict{}
	for _, c := range a.Conflicts {
		sort.Strings(c.Nodes)
		k := normalized(c.Key) + "|" + strings.Join(c.Nodes, ",") + "|" + normalized(c.Reason)
		if !seenConflicts[k] {
			seenConflicts[k] = true
			unique = append(unique, c)
		}
	}
	a.Conflicts = unique
	if len(a.Conflicts) == 0 {
		a.Passed = true
		s.mu.Lock()
		s.st.Reconciliation = a
		s.st.Phase = "reviewed draft"
		s.st.Error = ""
		s.st.Running = s.policyLocked().Trace
		s.eventLocked("Cross-branch contract checks passed; implementation remains unverified", "")
		s.saveLocked()
		next := s.st.Running
		s.mu.Unlock()
		return next
	}
	// A repair is one coordinated transaction, irrespective of source size.
	affected := map[string]bool{}
	for _, c := range a.Conflicts {
		for _, id := range c.Nodes {
			affected[id] = true
		}
	}
	if s.queueReconciliationApprovals(nodes, affected, a, digest) {
		return false
	}
	for _, n := range nodes {
		if n.Kind == "decision" {
			delete(affected, n.ID)
		}
	}
	if len(affected) == 0 {
		return finish(fmt.Errorf("conflicts remain between confirmed decisions; no editable branch can resolve them"))
	}
	return s.repairPartitioned(nodes, digest, a, affected, topic, call, key)
}
func (s *Server) handoffV7(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.st.Reconciliation
	passed := a.Passed && a.Digest == specDigest(s.st.Nodes) && s.st.Phase == "reviewed draft"
	w.Header().Set("Content-Disposition", `attachment; filename="crucible-plan.json"`)
	writeJSON(w, map[string]any{"topic": s.st.Topic, "phase": s.st.Phase, "nodes": s.st.Nodes, "contract_checks_passed": passed, "reconciliation": a, "verified": false, "note": "Planning draft; no implementation tests executed. Do not treat as certified."})
}

// Called outside the server lock. Persist approval status and evidence atomically.
func (s *Server) queueReconciliationApprovals(nodes []Node, affected map[string]bool, a Reconciliation, digest string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if specDigest(s.st.Nodes) != digest {
		s.st.Running = false
		s.st.Error = "Plan changed during reconciliation"
		s.saveLocked()
		return true
	}
	pending := 0
	for _, n := range nodes {
		if affected[n.ID] && n.Kind == "decision" && (n.ReconcileChoice == "" || n.ReconcileChoice != n.Choice) {
			i := s.indexLocked(n.ID)
			s.st.Nodes[i].Status = "approval"
			pending++
			s.eventLocked("Reconciliation decision requires approval", n.ID)
		}
	}
	if pending == 0 {
		return false
	}
	a.Passed = false
	s.st.Reconciliation = a
	s.st.Phase = "waiting: reconciliation approval"
	s.st.Error = ""
	s.st.Running = false
	s.saveLocked()
	return true
}

func extractNodeClaims(call modelCall, candidate Node) ([]Claim, error) {
	var all []Claim
	seen := map[Claim]bool{}
	windows := sourceWindows(specText(candidate), 10000, 800)
	for i := 0; i < len(windows); i++ {
		text := windows[i]
		var x struct {
			Claims *[]Claim `json:"claims"`
		}
		err := call("Contract extractor. Return only JSON.", "Extract all explicit shared interfaces, method signatures, types, units/index bases, formats, retry ownership/counts, dependencies, error semantics, version constraints. Use canonical semantic keys. Distinguish external vs internal contracts, production defaults vs test overrides, retry counts vs total attempts, and selected decisions vs rejected alternatives. Encode different contexts in distinct keys (for example timeout.production.default and timeout.test.override). Normalize equivalent values, including units. Only extract current obligations, not hypothetical examples or past alternatives. Quote ONLY the exact text of this node, never the project prompt, another node or instructions. Do not invent claims. Return {\"claims\":[{\"key\":\"...\",\"value\":\"...\",\"quote\":\"...\"}]} (empty only if none).\nNode "+candidate.ID+" SOURCE:\n"+text, &x, func() error {
			if x.Claims == nil {
				return fmt.Errorf("missing claims for %s", candidate.ID)
			}
			for _, c := range *x.Claims {
				if strings.TrimSpace(c.Key) == "" || strings.TrimSpace(c.Value) == "" || strings.TrimSpace(c.Quote) == "" || !strings.Contains(text, c.Quote) {
					return fmt.Errorf("ungrounded contract claim in %s: key=%q quote=%q", candidate.ID, c.Key, c.Quote)
				}
			}
			return nil
		})
		if contextFailure(err) && len(text) > 1024 {
			parts := sourceWindows(text, max(512, len(text)/2), 100)
			windows = append(append(append([]string(nil), windows[:i]...), parts...), windows[i+1:]...)
			i--
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, c := range *x.Claims {
			if !seen[c] {
				seen[c] = true
				all = append(all, c)
			}
		}
	}
	return all, nil
}

func reviewContractBatchPrimary(call modelCall, role, topic string, batch map[string][]Claim) ([]Conflict, error) {
	data, _ := json.Marshal(batch)
	var r struct {
		Conflicts *[]Conflict `json:"conflicts"`
	}
	err := call("Independent "+role+". Return only JSON.", "Compare ALL contracts in this review batch, including within each node and across nodes. Find contradictions even when keys differ, undefined methods, incompatible types and duplicate ownership. A missing definition outside this batch is not evidence of a conflict: only report incompatibilities supported by the supplied claims. Distinguish production defaults from test overrides, retry count from total attempts, and configurable limits from concrete settings. Do not report alternatives that were rejected, duplicate restatements, or hypothetical missing definitions. Report only concrete incompatibilities with both source claims. Do not dismiss incompatible claims as implementation discretion. Return {\"conflicts\":[{\"key\":\"contract\",\"nodes\":[\"node ID\"],\"reason\":\"specific incompatible claims and correction required\"}]} or empty array only if no conflicts. Project: "+topic+"\n"+string(data), &r, func() error {
		if r.Conflicts == nil {
			return fmt.Errorf("missing global review verdict")
		}
		for i, c := range *r.Conflicts {
			if strings.TrimSpace(c.Key) == "" || strings.TrimSpace(c.Reason) == "" || len(c.Nodes) == 0 {
				return fmt.Errorf("invalid conflict at index %d: nonempty key, reason and nodes required", i)
			}
			for _, id := range c.Nodes {
				if _, ok := batch[id]; !ok {
					return fmt.Errorf("unknown conflict node %s in review batch", id)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return *r.Conflicts, nil
}
