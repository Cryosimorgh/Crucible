package main

import (
	"fmt"
	"strings"
	"unicode"
)

type Routing struct {
	Full          bool     `json:"full"`
	Seats         int      `json:"seats"`
	DisableMemory bool     `json:"disable_memory"`
	Enabled       []string `json:"enabled"`
}
type ReviewRoute struct {
	Reason    string `json:"reason"`
	Members   int    `json:"members"`
	Challenge bool   `json:"challenge"`
}

func containsAny(s string, keys ...string) bool {
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}
func routeFor(n Node, decision bool, p Routing) ReviewRoute {
	maxSeats := p.Seats
	if maxSeats < 1 || maxSeats > 3 {
		maxSeats = 3
	}
	t := normalized(n.Title + " " + n.Gap)
	critical := decision || n.Depth == 0 || n.Difficulty >= 7 || n.Status == "review" || n.Attempts > 1 || containsAny(t, "architecture", "security", "credential", "authenticat", "authoriz", "safety", "migration", "payment", "shared schema", "contract", "integration", "concurren", "privacy", "encryption", "persistence", "save/load", "data loss", "permission", "critical", "transaction", "shared data", "protocol")
	if n.Status == "blocked" || n.Status == "queued" || n.Status == "working" {
		return ReviewRoute{"Pending planning", 0, false}
	}
	if p.Full {
		return ReviewRoute{"Full review", maxSeats, critical}
	}
	if decision {
		return ReviewRoute{"Decision with competing alternatives", maxSeats, true}
	}
	if n.Depth == 0 {
		return ReviewRoute{"Overall architecture", min(maxSeats, 2), true}
	}
	if critical {
		seats := 1
		if n.Difficulty >= 9 || n.Status == "review" || n.Attempts > 1 {
			seats = 2
		}
		return ReviewRoute{"Critical boundary or unresolved risk", min(maxSeats, seats), true}
	}
	if n.Status == "complete" && n.Baseline != "" && n.Gap == "" && n.Difficulty <= 4 && len(n.Findings) > 0 {
		return ReviewRoute{"Pinned reference and matching source hash", 0, false}
	}
	if n.Status == "complete" && n.Depth > 0 && n.Difficulty >= 1 && n.Difficulty <= 4 && n.Gap == "" && len(n.Findings) >= 2 && containsAny(normalized(strings.Join(n.Findings, " ")), "acceptance", "expected", "assert", "test:") {
		return ReviewRoute{"Routine work with explicit checks", 0, false}
	}
	return ReviewRoute{"Focused implementation check", 1, false}
}
func reviewRolesFor(route ReviewRoute, decision bool) []string {
	roles := []string{"implementation architect and scope controller", "evidence and consolidation reviewer", "integration and dependency specialist"}
	if decision {
		roles = []string{"decision reviewer", "decision reviewer for integration risk", "decision reviewer for evidence and cost"}
	}
	result := []string{}
	if route.Challenge {
		result = append(result, "adversarial QA and dependency auditor")
	}
	return append(result, roles[:route.Members]...)
}
func (r ReviewRoute) summary() string {
	return fmt.Sprintf("%s · %d council · adversarial %t", r.Reason, r.Members, r.Challenge)
}

// A source can be pinned only by the operator, never by model output.
func matchedBaseline(title string, runs []ResearchRun, pins []Baseline) string {
	for _, p := range pins {
		if p.Hash == "" || p.URL == "" || normalized(p.Task) != normalized(title) {
			continue
		}
		for _, r := range runs {
			for _, src := range r.Sources {
				if src.URL == p.URL && src.ContentHash == p.Hash && src.ContentHash == digestText(src.Excerpt) && len(src.Excerpt) > 30 && src.Kind != "repository metadata" {
					return p.URL
				}
			}
		}
	}
	return ""
}

// Merge related queued proposals only when both will be planned together.
// Preserve each mandatory gap and description for the planner and trace checks.
func relatedProposal(a, b string) bool {
	words := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if len(w) > 1 && !has([]string{"the", "and", "for", "specification", "implementation", "plan", "with", "of", "in"}, w) {
				m[w] = true
			}
		}
		return m
	}
	x, y := words(a), words(b)
	n := 0
	for k := range x {
		if y[k] {
			n++
		}
	}
	return normalized(a) == normalized(b) || (n >= 3 && n*2 >= min(len(x), len(y)))
}
