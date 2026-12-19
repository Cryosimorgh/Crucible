package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// A policy is authored before any consumer is edited. It is shared by all
// participating nodes, and is never an excuse to omit the final graph audit.
const repairVersion = 2
const maxRepairCycles = 3

type ResolutionGroup struct {
	Conflicts []Conflict `json:"conflicts"`
}
type Resolution struct {
	Policy  string            `json:"policy"`
	Targets map[string]string `json:"targets"`
}
type IssueTask struct {
	Group     int        `json:"group"`
	Conflicts []Conflict `json:"conflicts"`
}
type StagedValidation struct {
	IssueTasks  []IssueTask           `json:"issue_tasks,omitempty"`
	Claims      map[string][]Claim    `json:"claims"`
	Reviews     map[string][]Conflict `json:"reviews"`
	Budget      int                   `json:"budget"`
	Total       int                   `json:"total"`
	IssueChecks map[int][]Conflict    `json:"issue_checks"`
}

func effectiveNodes(original []Node, staged map[string]Node) []Node {
	out := append([]Node(nil), original...)
	for i, n := range out {
		if v, ok := staged[n.ID]; ok {
			out[i] = v
		}
	}
	return out
}
func conflictTargets(cs []Conflict) map[string]bool {
	m := map[string]bool{}
	for _, c := range cs {
		for _, id := range c.Nodes {
			m[id] = true
		}
	}
	return m
}
func editableTargets(cs []Conflict, ns []Node) map[string]bool {
	m := conflictTargets(cs)
	for _, n := range ns {
		if n.Kind != "branch" {
			delete(m, n.ID)
		}
	}
	return m
}
func groupRelated(a, b []Conflict) bool {
	nodes := conflictTargets(a)
	keys := map[string]bool{}
	for _, c := range a {
		keys[normalized(c.Key)] = true
	}
	for _, c := range b {
		if keys[normalized(c.Key)] {
			return true
		}
		for _, id := range c.Nodes {
			if nodes[id] {
				return true
			}
		}
	}
	return false
}
func coordinationGroups(cs []Conflict) []ResolutionGroup {
	// Keep connected issues together (e.g. timeout, retry count, and test budget)
	// instead of giving each node an independent architecture decision.
	var components []ResolutionGroup
	for _, c := range groupedConflicts(cs) {
		cur := ResolutionGroup{[]Conflict{c}}
		for i := 0; i < len(components); {
			if groupRelated(cur.Conflicts, components[i].Conflicts) {
				cur.Conflicts = append(cur.Conflicts, components[i].Conflicts...)
				components = append(components[:i], components[i+1:]...)
				i = 0
			} else {
				i++
			}
		}
		components = append(components, cur)
	}
	var groups []ResolutionGroup
	for _, g := range components {
		var batch []Conflict
		for _, c := range g.Conflicts {
			// Preserve every report. Large collections may have to be coordinated in
			// bounded groups, with earlier policies supplied to later groups.
			for _, part := range sourceWindows(c.Reason, 2500, 100) {
				v := c
				v.Reason = part
				next := append(append([]Conflict(nil), batch...), v)
				raw, _ := json.Marshal(next)
				if len(raw) > 5000 && len(batch) > 0 {
					groups = append(groups, ResolutionGroup{batch})
					batch = nil
				}
				batch = append(batch, v)
			}
		}
		if len(batch) > 0 {
			groups = append(groups, ResolutionGroup{batch})
		}
	}
	return groups
}
func policyContext(p Resolution, id string) string {
	return "Shared transaction policy: " + p.Policy + "\nLocal assignment for " + id + ": " + p.Targets[id]
}

// Model-facing context is a view of the durable evidence. Distinct node/key/value
// facts are preserved; duplicate quotes are represented by the shortest exact
// quote, and optional context may shrink on provider rejection. Full original
// evidence remains in WorkClaims and the final matrix review uses all claims.
func compactEvidence(cs map[string][]Claim, relevant map[string]bool, keys map[string]bool, quoteBudget int) (direct, other []string) {
	ids := make([]string, 0, len(relevant))
	for id := range relevant {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		facts := map[string]Claim{}
		for _, c := range cs[id] {
			k := normalized(c.Key) + "\x00" + normalized(c.Value)
			if old, ok := facts[k]; !ok || len(c.Quote) < len(old.Quote) {
				facts[k] = c
			}
		}
		ks := make([]string, 0, len(facts))
		for k := range facts {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			c := facts[k]
			line := fmt.Sprintf("%s %s=%s SOURCE EXCERPT: %s", id, c.Key, c.Value, boundedText(c.Quote, quoteBudget))
			if keys[normalized(c.Key)] {
				direct = append(direct, line)
			} else {
				other = append(other, line)
			}
		}
	}
	return
}
func coordinationPrompt(g ResolutionGroup, w *RepairWork, ns []Node, topic string, detail int) string {
	relevant := conflictTargets(g.Conflicts)
	keys := map[string]bool{}
	for _, c := range g.Conflicts {
		keys[normalized(c.Key)] = true
	}
	direct, extra := compactEvidence(w.WorkClaims, relevant, keys, max(128, detail/5))
	var names, anchors, earlier []string
	for _, n := range ns {
		if relevant[n.ID] {
			names = append(names, n.ID+": "+n.Title)
		}
		if n.Kind == "decision" && n.Choice != "" && (relevant[n.ID] || detail >= 3000) {
			anchors = append(anchors, n.ID+": "+n.Choice)
		}
	}
	for i, p := range w.Policies {
		if i < len(w.Groups) && groupRelated(g.Conflicts, w.Groups[i].Conflicts) {
			earlier = append(earlier, p.Policy)
		}
	}
	reports, _ := json.Marshal(g.Conflicts)
	return "Project: " + topic + "\nParticipating nodes: " + strings.Join(names, "; ") + "\nSelected decisions (immutable): " + strings.Join(anchors, "; ") + "\nConflict reports: " + string(reports) + "\nExact-key facts: " + strings.Join(direct, "\n") + "\nRelated claims: " + boundedText(strings.Join(extra, "\n"), detail) + "\nAlready coordinated neighboring policies: " + boundedText(strings.Join(earlier, "\n"), max(256, detail/2)) + "\nPrior failure and strategy: " + boundedText(w.Feedback, max(500, detail/2))
}
func resolveGroup(call modelCall, g ResolutionGroup, w *RepairWork, ns []Node, topic string) (Resolution, error) {
	var out Resolution
	target := editableTargets(g.Conflicts, ns)
	ids := make([]string, 0, len(target))
	for id := range target {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return out, fmt.Errorf("no editable branch for coordinated conflict group")
	}
	strategy := []string{"Reconcile the producer/consumer contracts and distinguish contexts before assigning edits.", "Reconsider the root decision. Derive a new complete shared contract first, then derive every consumer's changes from it. Avoid the failed policy.", "Compare at least two viable coherent contract designs; choose one that satisfies the original requirements and all affected tests. Do not repeat a failed repair."}[min(w.Cycle, maxRepairCycles-1)]
	suffix := "\n" + strategy + "\nResolve ALL reported issues together. Explicitly distinguish production defaults from test overrides, retry count from attempts, total duration from per-call limits, and optional/skippable tests from mandatory ones when relevant. A false conflict can be resolved by documenting why the contracts have different scopes; do not invent new requirements. Preserve scope, tests and selected decisions. Produce ONE shared policy and a concrete local assignment for every editable node; a node may need no change if its contract is already correct. Do not assign edits to decisions. Use concise, exact values and names. Return {\"policy\":\"...\",\"targets\":{\"node ID\":\"local assignment\"}}. Required target IDs: " + strings.Join(ids, ", ")
	var err error
	for _, detail := range []int{4500, 2000, 800, 256} {
		prompt := coordinationPrompt(g, w, ns, topic, detail) + suffix
		err = call("Coordinated contract resolution architect. Return only JSON.", prompt, &out, func() error {
			if strings.TrimSpace(out.Policy) == "" || len(out.Policy) > 6000 {
				return fmt.Errorf("missing or oversized shared policy")
			}
			if len(out.Targets) != len(target) {
				return fmt.Errorf("shared policy must assign every editable node")
			}
			for id, v := range out.Targets {
				if !target[id] || strings.TrimSpace(v) == "" || len(v) > 3000 {
					return fmt.Errorf("invalid local assignment %s", id)
				}
			}
			return nil
		})
		if !contextFailure(err) {
			break
		}
	}
	return out, err
}
func coordinatedJobs(groups []ResolutionGroup, ns []Node) []RepairJob {
	var out []RepairJob
	for i, g := range groups {
		targets := editableTargets(g.Conflicts, ns)
		for _, n := range ns {
			if targets[n.ID] {
				out = append(out, RepairJob{Node: n.ID, Conflicts: g.Conflicts, Group: i})
			}
		}
	}
	return out
}
func reviewIDFor(batch map[string][]Claim, role, topic string) string {
	b, _ := json.Marshal(batch)
	h := sha256.Sum256([]byte("contract-review-v2\x00" + role + "\x00" + topic + "\x00" + string(b)))
	return fmt.Sprintf("%x", h)
}
func reviewRoles() []string {
	return []string{"interface compatibility adversary", "integration and acceptance-test adversary"}
}

// Recheck the original issues explicitly, not just whatever the next generic
// reviewer happens to notice. Missing evidence is not a passing verdict.
func checkResolvedGroup(call modelCall, g ResolutionGroup, p Resolution, v *StagedValidation, ns []Node, topic string) ([]Conflict, error) {
	relevant := conflictTargets(g.Conflicts)
	claims := map[string][]Claim{}
	for id := range relevant {
		claims[id] = v.Claims[id]
	}
	var b strings.Builder
	for _, n := range ns {
		if relevant[n.ID] {
			fmt.Fprintf(&b, "%s %s\n", n.ID, n.Title)
		}
	}
	reports, _ := json.Marshal(g.Conflicts)
	keys := map[string]bool{}
	for _, f := range g.Conflicts {
		keys[normalized(f.Key)] = true
	}
	// The global gate reviews the full evidence matrix. This targeted check needs
	// original reports and final facts; the policy is guidance, not evidence.
	suffix := "\nEvaluate EACH original issue against the assembled staged transaction, not an isolated edit. Distinguish scoped values and false positives from actual contradictions. A policy proposal alone is not evidence of implementation in the staged specifications. Return {\"checks\":[{\"index\":0,\"status\":\"resolved|not_conflict|unresolved\",\"reason\":\"specific evidence or missing evidence\"}]} with exactly one check for every issue; unresolved if evidence is insufficient."

	var reply struct {
		Checks *[]struct {
			Index  int    `json:"index"`
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"checks"`
	}
	var err error
	for _, detail := range []int{5000, 2000, 800, 256} {
		direct, other := compactEvidence(claims, relevant, keys, max(128, detail/5))
		prompt := "Project: " + topic + "\nNodes: " + b.String() + "\nOriginal issues (indexed in order): " + string(reports) + "\nShared resolution: " + boundedText(p.Policy, max(700, detail/2)) + "\nStaged exact-key facts: " + strings.Join(direct, "\n") + "\nOther staged claims: " + boundedText(strings.Join(other, "\n"), detail) + suffix
		err = call("Independent coordinated transaction issue adversary. Return only JSON.", prompt, &reply, func() error {
			if reply.Checks == nil || len(*reply.Checks) != len(g.Conflicts) {
				return fmt.Errorf("incomplete original issue coverage")
			}
			seen := map[int]bool{}
			for _, x := range *reply.Checks {
				if x.Index < 0 || x.Index >= len(g.Conflicts) || seen[x.Index] || strings.TrimSpace(x.Reason) == "" || (x.Status != "resolved" && x.Status != "not_conflict" && x.Status != "unresolved") {
					return fmt.Errorf("invalid issue verdict")
				}
				seen[x.Index] = true
			}
			return nil
		})
		if !contextFailure(err) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	var out []Conflict
	for _, x := range *reply.Checks {
		if x.Status == "unresolved" {
			c := g.Conflicts[x.Index]
			c.Reason = "Staged transaction still unresolved: " + x.Reason
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Server) repairPartitioned(nodes []Node, digest string, a Reconciliation, affected map[string]bool, topic string, call modelCall, key string) bool {
	save := func(err error) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if specDigest(s.st.Nodes) != digest {
			s.st.Error = "Plan changed during coordinated repair"
			s.st.Running = false
			s.saveLocked()
			return false
		}
		s.st.Reconciliation = a
		if err != nil {
			a.RepairWork.Failures++
			s.st.Error = safeDiagnostic(err, key)
			s.st.Running = false
			s.st.Phase = "blocked: coordinated repair"
		} else {
			s.st.Error = ""
			s.st.Phase = "contract reconciliation: coordinated repair"
		}
		s.saveLocked()
		return err == nil
	}
	event := func(message, id string) { s.mu.Lock(); s.eventLocked(message, id); s.mu.Unlock() }
	if a.RepairWork == nil || a.RepairWork.Digest != digest || a.RepairWork.Version != repairVersion {
		// v0.12 staged fragments were never globally validated. Do not promote them.
		// Preserve the active plan, prior contract extraction, and review history.
		a.RepairWork = &RepairWork{Version: repairVersion, Digest: digest, Staged: map[string]Node{}, Groups: coordinationGroups(a.Conflicts), WorkClaims: a.Claims}
		event("Preparing one shared repair policy for each connected conflict group", "")
	}
	w := a.RepairWork
	if w.ClaimCache == nil {
		w.ClaimCache = map[string][]Claim{}
	}
	if w.ReviewCache == nil {
		w.ReviewCache = map[string][]Conflict{}
	}
	if w.WorkClaims == nil {
		w.WorkClaims = map[string][]Claim{}
	}
	if w.Exhausted {
		return save(fmt.Errorf("coordinated repair exhausted %d distinct strategies; original plan preserved", maxRepairCycles))
	}
	candidate := effectiveNodes(nodes, w.Staged)
	// Replan the transaction, not a single rejected edit. A previous accepted
	// local edit remains staged, but every affected contract is checked again.
	reconsider := func(cs []Conflict, claims map[string][]Claim, reason string) bool {
		w.Cycle++
		w.Feedback = reason
		w.PriorPolicies = append([]Resolution(nil), w.Policies...)
		if w.Cycle >= maxRepairCycles {
			w.Exhausted = true
			return save(fmt.Errorf("coordinated repair failed after %d strategies: %s", maxRepairCycles, reason))
		}
		w.Groups = coordinationGroups(append(append([]Conflict(nil), a.Conflicts...), cs...))
		w.WorkClaims = map[string][]Claim{}
		for id, cc := range claims {
			w.WorkClaims[id] = cc
		}
		for id := range w.Staged {
			delete(w.WorkClaims, id)
		}
		w.Policies = nil
		w.Jobs = nil
		w.Cursor = 0
		w.Windows = nil
		w.WindowCursor = 0
		w.Validation = nil
		w.FailedLocal = false
		event(fmt.Sprintf("Reconsidering complete repair transaction, strategy %d/%d", w.Cycle+1, maxRepairCycles), "")
		return save(nil)
	}
	if w.Validation == nil && len(w.Policies) < len(w.Groups) {
		for _, n := range candidate {
			if _, ok := w.WorkClaims[n.ID]; !ok {
				cc, err := extractNodeClaims(call, n)
				if err != nil {
					var ex validationExhausted
					if errors.As(err, &ex) {
						return reconsider(flattenGroups(w.Groups), w.WorkClaims, "Re-extraction failed: "+err.Error())
					}
					return save(err)
				}
				w.WorkClaims[n.ID] = cc
				return save(nil)
			}
		}
		i := len(w.Policies)
		g := w.Groups[i]
		// Feed rejected policy into the next strategy rather than repeating it.
		if len(w.PriorPolicies) > 0 {
			b, _ := json.Marshal(w.PriorPolicies)
			w.Feedback = boundedText(w.Feedback, 1200) + "\nPrevious rejected policies: " + boundedText(string(b), 1800)
			w.PriorPolicies = nil
		}
		var research string
		if s.policy().Research {
			for _, c := range g.Conflicts {
				s.issueEvidence(topic, "", c.Key+" "+c.Reason)
			}
			research = s.cachedEvidence()
		}
		repairCall := func(system, prompt string, v any, validate func() error) error {
			return call(system, prompt+research, v, validate)
		}
		p, err := resolveGroup(repairCall, g, w, candidate, topic)
		if contextFailure(err) && len(g.Conflicts) > 1 {
			mid := len(g.Conflicts) / 2
			w.Groups = append(append(append([]ResolutionGroup(nil), w.Groups[:i]...), ResolutionGroup{g.Conflicts[:mid]}, ResolutionGroup{g.Conflicts[mid:]}), w.Groups[i+1:]...)
			return save(nil)
		}
		if err != nil {
			var x validationExhausted
			if errors.As(err, &x) {
				return reconsider(flattenGroups(w.Groups), w.WorkClaims, err.Error())
			}
			return save(err)
		}
		w.Policies = append(w.Policies, p)
		event(fmt.Sprintf("Shared repair policy %d/%d established", len(w.Policies), len(w.Groups)), "")
		return save(nil)
	}
	if w.Validation == nil && w.Jobs == nil {
		w.Jobs = coordinatedJobs(w.Groups, candidate)
		if w.Jobs == nil {
			w.Jobs = []RepairJob{}
		}
		return save(nil)
	}
	if w.Validation == nil && w.Cursor < len(w.Jobs) {
		job := w.Jobs[w.Cursor]
		var n Node
		for _, v := range candidate {
			if v.ID == job.Node {
				n = v
				break
			}
		}
		if n.Kind != "branch" || job.Group >= len(w.Policies) {
			return save(fmt.Errorf("invalid coordinated repair target %s", job.Node))
		}
		pol := w.Policies[job.Group]
		local := policyContext(pol, job.Node)
		meta := "Project: " + topic + "\nTarget: " + job.Node + "\n" + local

		if w.Windows == nil {
			w.Windows = sourceWindows(editableSource(n), 6500, 0)
			w.WindowCursor = 0
		}
		if w.WindowCursor >= len(w.Windows) {
			w.Cursor++
			w.Windows = nil
			w.WindowCursor = 0
			return save(nil)
		}
		window := w.Windows[w.WindowCursor]
		updated, err := repairWindowWithPolicy(call, n, meta, window, local)
		if contextFailure(err) {
			if len(window) > 768 {
				parts := sourceWindows(window, max(512, len(window)/2), 0)
				w.Windows = append(append(append([]string(nil), w.Windows[:w.WindowCursor]...), parts...), w.Windows[w.WindowCursor+1:]...)
				return save(nil)
			}
			// If a minimal source window still overflows, rethink a more compact policy.
			return reconsider(flattenGroups(w.Groups), w.WorkClaims, "Provider context limit on a minimal local edit; produce a more compact shared policy and assignment.")
		}
		if err != nil {
			var exhausted validationExhausted
			if errors.As(err, &exhausted) {
				return reconsider(flattenGroups(w.Groups), w.WorkClaims, "Repeated local preservation rejection in "+job.Node+": "+err.Error())
			}
			return save(err)
		}
		if specText(updated) != specText(n) {
			w.Staged[job.Node] = updated
		}
		w.WindowCursor++
		if w.WindowCursor == len(w.Windows) {
			w.Cursor++
			w.Windows = nil
			w.WindowCursor = 0
		}
		event(fmt.Sprintf("Staged coordinated repair: %d/%d jobs", w.Cursor, len(w.Jobs)), job.Node)
		return save(nil)
	}
	if w.Validation == nil {
		w.Validation = &StagedValidation{Claims: map[string][]Claim{}, Reviews: map[string][]Conflict{}, IssueChecks: map[int][]Conflict{}, Budget: 12000}
		event("All edits staged; auditing the complete candidate graph before publication", "")
		return save(nil)
	}
	v := w.Validation
	// Fresh extraction of the ENTIRE candidate, with context-scoped contracts.
	// An old v0.12 claim is not accepted as evidence for the rewritten graph.
	for _, n := range candidate {
		if _, ok := v.Claims[n.ID]; ok {
			continue
		}
		cacheKey := nodeClaimCacheKey(n)
		if cs, ok := w.ClaimCache[cacheKey]; ok {
			v.Claims[n.ID] = cs
			return save(nil)
		}
		cs, err := extractNodeClaims(call, n)
		if err != nil {
			var ex validationExhausted
			if errors.As(err, &ex) {
				return reconsider(flattenGroups(w.Groups), w.WorkClaims, "Candidate extraction failed in "+n.ID+": "+err.Error())
			}
			return save(err)
		}
		v.Claims[n.ID] = cs
		w.ClaimCache[cacheKey] = cs
		event("Staged contract extraction: "+n.ID, n.ID)
		return save(nil)
	}
	// Validate each original issue as well as the whole current matrix. The
	// source-based check cannot be skipped because a generic reviewer says GO.
	if v.IssueTasks == nil {
		for i, g := range w.Groups {
			v.IssueTasks = append(v.IssueTasks, IssueTask{Group: i, Conflicts: g.Conflicts})
		}
		return save(nil)
	}
	for i, task := range v.IssueTasks {
		if _, ok := v.IssueChecks[i]; ok {
			continue
		}
		cs, err := checkResolvedGroup(call, ResolutionGroup{Conflicts: task.Conflicts}, w.Policies[task.Group], v, candidate, topic)
		if contextFailure(err) && len(task.Conflicts) > 1 {
			mid := len(task.Conflicts) / 2
			left, right := task, task
			left.Conflicts = task.Conflicts[:mid]
			right.Conflicts = task.Conflicts[mid:]
			v.IssueTasks = append(append(append([]IssueTask(nil), v.IssueTasks[:i]...), left, right), v.IssueTasks[i+1:]...)
			return save(nil)
		}
		if err != nil {
			var ex validationExhausted
			if errors.As(err, &ex) {
				return reconsider(flattenGroups(w.Groups), v.Claims, "Original issue audit failed: "+err.Error())
			}
			return save(err)
		}
		v.IssueChecks[i] = cs
		event(fmt.Sprintf("Original issue audit %d/%d", len(v.IssueChecks), len(v.IssueTasks)), "")
		return save(nil)
	}
	blocks, err := contractBlocks(v.Claims, v.Budget)
	if err != nil {
		return save(err)
	}
	v.Total = len(reviewRoles()) * len(blocks) * (len(blocks) + 1) / 2
	var conflicts []Conflict
	conflicts = append(conflicts, claimConflicts(v.Claims)...)
	for _, cs := range v.IssueChecks {
		conflicts = append(conflicts, cs...)
	}
	for i := range blocks {
		for j := i; j < len(blocks); j++ {
			batch := blocks[i]
			if i != j {
				batch = combineBlocks(batch, blocks[j])
			}
			for _, role := range reviewRoles() {
				id := reviewIDFor(batch, role, topic)
				if cs, ok := v.Reviews[id]; ok {
					conflicts = append(conflicts, cs...)
					continue
				}
				if cs, ok := w.ReviewCache[id]; ok {
					v.Reviews[id] = cs
					return save(nil)
				}
				cs, err := reviewContractBatch(call, role, topic, batch)
				if contextFailure(err) && v.Budget > 2048 {
					v.Budget = max(2048, v.Budget/2)
					v.Reviews = map[string][]Conflict{}
					return save(nil)
				}
				if err != nil {
					var ex validationExhausted
					if errors.As(err, &ex) {
						return reconsider(flattenGroups(w.Groups), v.Claims, "Candidate matrix audit failed: "+err.Error())
					}
					return save(err)
				}
				v.Reviews[id] = cs
				w.ReviewCache[id] = cs
				event(fmt.Sprintf("Staged graph validation: %d/%d review batches", len(v.Reviews), v.Total), "")
				return save(nil)
			}
		}
	}
	if len(conflicts) > 0 {
		reason := "Assembled candidate still has " + fmt.Sprint(len(conflicts)) + " unresolved reports. " + w.Feedback
		return reconsider(conflicts, v.Claims, reason)
	}
	// The active project has remained untouched throughout all repair cycles.
	// Publish only after exact evidence, original issue and global review gates.
	s.mu.Lock()
	defer s.mu.Unlock()
	if specDigest(s.st.Nodes) != digest {
		s.st.Error = "Plan changed during coordinated repair"
		s.st.Running = false
		s.saveLocked()
		return false
	}
	for i, n := range candidate {
		if specText(n) != specText(nodes[i]) {
			a.History = append(a.History, RepairRecord{nodes[i], "Validated coordinated contract transaction"})
			s.st.Nodes[i] = n
		}
	}
	a.Round += w.Cycle + 1
	a.Digest = specDigest(s.st.Nodes)
	a.Claims = v.Claims
	a.Conflicts = nil
	a.Reviews = v.Reviews
	a.ReviewTotal = v.Total
	a.ReviewBudget = v.Budget
	a.RepairWork = nil
	a.Passed = true
	s.st.Reconciliation = a
	s.st.Phase = "reviewed draft"
	s.st.Error = ""
	s.st.Running = s.policyLocked().Trace
	s.eventLocked("Coordinated repair transaction validated and committed; implementation remains unverified", "")
	s.saveLocked()
	return s.st.Running
}
func flattenGroups(groups []ResolutionGroup) []Conflict {
	var cs []Conflict
	for _, g := range groups {
		cs = append(cs, g.Conflicts...)
	}
	return cs
}

func nodeClaimCacheKey(n Node) string {
	h := sha256.Sum256([]byte("scoped-v2\x00" + n.ID + "\x00" + specText(n)))
	return fmt.Sprintf("%x", h)
}
