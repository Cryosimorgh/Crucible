package main

import (
	"fmt"
	"strings"
)

// Only explicit commitments count. A proposal or an unresolved fork is not a choice.
func commitments(nodes []Node) map[string]string {
	m := map[string]string{}
	for _, n := range nodes {
		if n.Kind != "branch" || n.Status != "complete" {
			continue
		}
		for _, line := range append(strings.Split(n.Description, "\n"), n.Findings...) {
			key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
			if ok && normalized(key) == "commit" && strings.TrimSpace(val) != "" {
				topic, choice, typed := strings.Cut(val, "=")
				if typed && normalized(topic) != "" && normalized(choice) != "" {
					m[normalized(topic)] = strings.TrimSpace(choice)
				} else if strings.Contains(normalized(n.Title), "platform") && strings.Contains(normalized(n.Title), "decision") {
					m["platform"] = strings.TrimSpace(val)
				}
			}
		}
	}
	for _, n := range nodes {
		if n.Kind == "decision" && n.Choice != "" {
			m[decisionKey(n.Title)] = n.Choice
		}
	}
	return m
}
func decisionKey(question string) string {
	q := normalized(strings.TrimRight(question, " ?.!"))
	if strings.Contains(q, "platform") && (strings.Contains(q, "language") || strings.HasPrefix(q, "which platform should")) {
		return "platform"
	}
	return q
}
func checkDecisions(out planReply, m map[string]string) error {
	if d := out.Decision; d != nil {
		if choice, ok := m[decisionKey(d.Question)]; ok {
			return fmt.Errorf("decision already resolved as %s, use it and return decision null", choice)
		}
	}
	// Free-form descriptions can be equivalent despite different wording.
	// The contract reviewers check semantic conflicts separately.
	return nil
}
