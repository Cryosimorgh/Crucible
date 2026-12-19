package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Staged repairs operate on immutable source fields. A rejected or interrupted
// job cannot publish half a repair to the active project graph.
type RepairJob struct {
	Node      string     `json:"node"`
	Conflicts []Conflict `json:"conflicts"`
	Group     int        `json:"group,omitempty"`
}
type RepairWork struct {
	ClaimCache    map[string][]Claim    `json:"claim_cache,omitempty"`
	ReviewCache   map[string][]Conflict `json:"review_cache,omitempty"`
	Version       int                   `json:"version,omitempty"`
	Groups        []ResolutionGroup     `json:"groups,omitempty"`
	Policies      []Resolution          `json:"policies,omitempty"`
	Cycle         int                   `json:"cycle,omitempty"`
	Feedback      string                `json:"feedback,omitempty"`
	PriorPolicies []Resolution          `json:"prior_policies,omitempty"`
	WorkClaims    map[string][]Claim    `json:"work_claims,omitempty"`
	Validation    *StagedValidation     `json:"validation,omitempty"`
	Exhausted     bool                  `json:"exhausted,omitempty"`
	FailedLocal   bool                  `json:"failed_local,omitempty"`
	Digest        string                `json:"digest"`
	Jobs          []RepairJob           `json:"jobs"`
	Cursor        int                   `json:"cursor"`
	Staged        map[string]Node       `json:"staged"`
	Windows       []string              `json:"windows,omitempty"`
	WindowCursor  int                   `json:"window_cursor,omitempty"`
	Failures      int                   `json:"failures,omitempty"`
}
type modelCall func(string, string, any, func() error) error

func sourceWindows(text string, size, overlap int) []string {
	if len(text) <= size {
		return []string{text}
	}
	if size < 8 || overlap < 0 || overlap >= size/2 {
		panic("invalid source window geometry")
	}
	var out []string
	for start := 0; start < len(text); {
		end := min(start+size, len(text))
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		// Prefer complete lines, but still support very long individual findings.
		if end < len(text) {
			if at := strings.LastIndexByte(text[start:end], '\n'); at >= size*2/3 {
				end = start + at + 1
			}
		}
		out = append(out, text[start:end])
		if end == len(text) {
			break
		}
		start = end - overlap
		for start < end && !utf8.RuneStart(text[start]) {
			start++
		}
	}
	return out
}

// Keep distinct reported evidence while coalescing repeated key/node reports.
func groupedConflicts(conflicts []Conflict) []Conflict {
	groups := map[string]Conflict{}
	for _, c := range conflicts {
		nodes := append([]string(nil), c.Nodes...)
		sort.Strings(nodes)
		uniq := nodes[:0]
		for _, id := range nodes {
			if len(uniq) == 0 || uniq[len(uniq)-1] != id {
				uniq = append(uniq, id)
			}
		}
		key := normalized(c.Key) + "\x00" + strings.Join(uniq, ",")
		g, ok := groups[key]
		if !ok {
			g = Conflict{Key: c.Key, Nodes: uniq}
		}
		// Split already grouped reports on re-entry; do not multiply them on every rethink.
		for _, reason := range strings.Split(c.Reason, "\n--- report ---\n") {
			duplicate := false
			for _, r := range strings.Split(g.Reason, "\n--- report ---\n") {
				if normalized(r) == normalized(reason) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				if g.Reason != "" {
					g.Reason += "\n--- report ---\n"
				}
				g.Reason += reason
			}
		}
		groups[key] = g
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Conflict, 0, len(keys))
	for _, k := range keys {
		out = append(out, groups[k])
	}
	return out
}
func repairJobs(conflicts []Conflict, affected map[string]bool) []RepairJob {
	// Group by target, then bounded batches of conflict reports. Never call the
	// model once for each duplicate report from overlapping review partitions.
	byNode := map[string][]Conflict{}
	for _, c := range groupedConflicts(conflicts) {
		for _, id := range c.Nodes {
			if affected[id] {
				for _, part := range sourceWindows(c.Reason, 2500, 100) {
					x := c
					x.Reason = part
					byNode[id] = append(byNode[id], x)
				}
			}
		}
	}
	ids := make([]string, 0, len(byNode))
	for id := range byNode {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var jobs []RepairJob
	for _, id := range ids {
		var batch []Conflict
		for _, c := range byNode[id] {
			next := append(append([]Conflict(nil), batch...), c)
			raw, _ := json.Marshal(next)
			if len(raw) > 4500 && len(batch) > 0 {
				jobs = append(jobs, RepairJob{Node: id, Conflicts: batch})
				batch = nil
			}
			batch = append(batch, c)
		}
		if len(batch) > 0 {
			jobs = append(jobs, RepairJob{Node: id, Conflicts: batch})
		}
	}
	return jobs
}

// Compact grounded edits preserve every untouched byte, including unrelated
// acceptance tests. Council findings are historic review records, not editable
// obligations. A rejected patch is regenerated with reviewer feedback.
type spanEdit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

func isCouncilFinding(f string) bool {
	return strings.HasPrefix(f, "integration and dependency specialist:") || strings.HasPrefix(f, "implementation architect and scope controller:") || strings.HasPrefix(f, "adversarial QA and dependency auditor:") || strings.HasPrefix(f, "evidence and consolidation reviewer:")
}
func applySpan(n Node, e spanEdit) (Node, error) {
	if strings.TrimSpace(e.Old) == "" || strings.TrimSpace(e.New) == "" || e.Old == e.New {
		return n, fmt.Errorf("empty or unchanged repair edit")
	}
	count := strings.Count(n.Description, e.Old)
	for _, f := range n.Findings {
		if !isCouncilFinding(f) {
			count += strings.Count(f, e.Old)
		}
	}
	if count != 1 {
		return n, fmt.Errorf("repair quote must occur exactly once in editable source; provide a longer unique span")
	}
	n.Findings = append([]string(nil), n.Findings...)
	n.Description = strings.Replace(n.Description, e.Old, e.New, 1)
	for i, f := range n.Findings {
		if !isCouncilFinding(f) {
			n.Findings[i] = strings.Replace(f, e.Old, e.New, 1)
		}
	}
	return n, nil
}
func editableSource(n Node) string {
	var f []string
	f = append(f, n.Description)
	for _, x := range n.Findings {
		if !isCouncilFinding(x) {
			f = append(f, x)
		}
	}
	return strings.Join(f, "\n")
}
func repairEvidence(job RepairJob, a Reconciliation, nodes []Node) string {
	relevant := map[string]bool{}
	keys := map[string]bool{}
	for _, c := range job.Conflicts {
		keys[normalized(c.Key)] = true
		for _, id := range c.Nodes {
			relevant[id] = true
		}
	}
	var evidence []string
	ids := make([]string, 0, len(relevant))
	for id := range relevant {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, c := range a.Claims[id] {
			if keys[normalized(c.Key)] {
				evidence = append(evidence, fmt.Sprintf("%s %s=%s SOURCE: %s", id, c.Key, c.Value, c.Quote))
			}
		}
	}
	var anchors []string
	for _, x := range nodes {
		if relevant[x.ID] && x.Kind == "decision" && x.Choice != "" {
			anchors = append(anchors, x.ID+": "+x.Choice)
		}
	}
	raw, _ := json.Marshal(job.Conflicts)
	return "Conflict reports: " + string(raw) + "\nExact-key evidence: " + strings.Join(evidence, "\n") + "\nRead-only decisions: " + strings.Join(anchors, "\n")
}

func repairWindow(call modelCall, n Node, meta, window string) (Node, error) {
	return repairWindowWithPolicy(call, n, meta, window, "Preserve the local source obligations.")
}
func repairWindowWithPolicy(call modelCall, n Node, meta, window, local string) (Node, error) {
	prompt := meta + "\nApply the shared transaction policy to this source window. Do not select a new policy independently. Only edit local obligations assigned to this node; peer nodes are edited separately in the same transaction. Do not invent new interfaces, change approved decisions, or delete requirements/tests. Return {\"edits\":[{\"old\":\"exact unique source span\",\"new\":\"corrected span\"}]} or empty edits if already consistent. Each old span must occur entirely within one original field.\nSOURCE:\n" + window
	feedback := ""
	for rethink := 0; rethink < 3; rethink++ {
		var r struct {
			Edits *[]spanEdit `json:"edits"`
		}
		candidate := n
		err := call("Bounded contract repair engineer. Return only JSON.", prompt+feedback, &r, func() error {
			if r.Edits == nil {
				return fmt.Errorf("missing edits")
			}
			tmp := n
			for _, e := range *r.Edits {
				if !strings.Contains(window, e.Old) {
					return fmt.Errorf("edit not grounded in window")
				}
				if len(e.Old)+len(e.New) > 6000 {
					return fmt.Errorf("edit exceeds bounded span size")
				}
				var err error
				tmp, err = applySpan(tmp, e)
				if err != nil {
					return err
				}
			}
			candidate = tmp
			return nil
		})
		if err != nil {
			return n, err
		}
		if len(*r.Edits) == 0 {
			return n, nil
		}
		var verdict struct {
			Accept *bool  `json:"accept"`
			Reason string `json:"reason"`
		}
		raw, _ := json.Marshal(*r.Edits)
		err = call("Independent bounded repair preservation adversary. Return only JSON.", local+"\nReview ONLY local preservation and compliance with the assigned shared policy. Check the exact original/new spans in the supplied local source. Reject lost requirements/tests, unauthorized scope changes, or locally incorrect edits. Do NOT reject because a peer node is still unedited, or because another window needs more work. Those checks occur on the complete staged transaction. Return {\"accept\":true or false,\"reason\":\"...\"}.\nLocal source:\n"+window+"\nProposed edits:\n"+string(raw), &verdict, func() error {
			if verdict.Accept == nil || strings.TrimSpace(verdict.Reason) == "" {
				return fmt.Errorf("missing preservation verdict")
			}
			return nil
		})
		if err != nil {
			return n, err
		}
		if *verdict.Accept {
			return candidate, nil
		}
		feedback = "\nPrevious repair rejected by independent reviewer: " + boundedText(verdict.Reason, 1200) + ". Use a different strategy: explicitly map each local obligation to the shared policy, preserve every acceptance criterion, and rewrite the affected exact spans together. Do not require peer edits in this operation."
	}
	return n, validationExhausted{fmt.Errorf("repair repeatedly rejected after three candidate revisions: %s", feedback)}
}
