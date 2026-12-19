package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Keep accepted batch checkpoints intact. A failed model response is not a
// defect in the plan; try a different output contract before reconsidering it.
func reviewContractBatch(call modelCall, role, topic string, batch map[string][]Claim) ([]Conflict, error) {
	cs, err := reviewContractBatchPrimary(call, role, topic, batch)
	if err == nil {
		return cs, nil
	}
	var ex validationExhausted
	if !errors.As(err, &ex) {
		return nil, err
	}
	ids := make([]string, 0, len(batch))
	for id := range batch {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	facts := []indexedFact{}
	for _, id := range ids {
		for _, c := range batch[id] {
			facts = append(facts, indexedFact{Node: id, Claim: c})
		}
	}
	// Recovery is bounded by work, not by a planning-depth cap. No successful
	// verdict is fabricated when the model cannot review even a minimal window.
	remaining := 64
	cs, err = reviewIndexed(call, role, topic, facts, &remaining)
	if err != nil {
		return nil, fmt.Errorf("review recovery failed for %d claims: %w", len(facts), err)
	}
	return cs, nil
}

type indexedFact struct {
	Node string `json:"node"`
	Claim
}

type indexedConflict struct {
	A      *int   `json:"a"`
	B      *int   `json:"b"`
	Reason string `json:"reason"`
}

func reviewIndexed(call modelCall, role, topic string, facts []indexedFact, remaining *int) ([]Conflict, error) {
	if *remaining <= 0 {
		return nil, validationExhausted{fmt.Errorf("indexed review recovery work exhausted")}
	}
	*remaining--
	data, _ := json.Marshal(facts)
	var r struct {
		Conflicts *[]indexedConflict `json:"conflicts"`
	}
	err := call("Independent "+role+"; indexed review recovery. Return one JSON object only.", "Project: "+topic+"\nThe following JSON array contains all claims in this review window, in zero-based index order. Compare every claim against every other claim in this window, including claims from the same node. Check incompatible types, interfaces, ownership, and requirements. Distinguish different scopes, test overrides, alternatives and defaults. Missing external evidence is not a contradiction. Return only {\"conflicts\":[{\"a\":0,\"b\":1,\"reason\":\"concrete incompatible statements and required correction\"}]} or {\"conflicts\":[]} if none. Use actual zero-based claim indices, not node IDs. A single claim that is internally contradictory may use the same index twice. No markdown or trailing text.\nClaims: "+string(data), &r, func() error {
		if r.Conflicts == nil {
			return fmt.Errorf("missing indexed conflicts array")
		}
		for i, c := range *r.Conflicts {
			if c.A == nil || c.B == nil || *c.A < 0 || *c.B < 0 || *c.A >= len(facts) || *c.B >= len(facts) || strings.TrimSpace(c.Reason) == "" {
				return fmt.Errorf("invalid indexed conflict %d: both indices must be within 0..%d and reason nonempty", i, len(facts)-1)
			}
		}
		return nil
	})
	if err == nil {
		out := []Conflict{}
		for _, c := range *r.Conflicts {
			a, b := facts[*c.A], facts[*c.B]
			ns := []string{a.Node}
			if a.Node != b.Node {
				ns = append(ns, b.Node)
			}
			sort.Strings(ns)
			keys := []string{a.Key, b.Key}
			sort.Strings(keys)
			k := keys[0]
			if keys[0] != keys[1] {
				k = strings.Join(keys, " / ")
			}
			out = append(out, Conflict{Key: k, Nodes: ns, Reason: c.Reason})
		}
		return out, nil
	}
	var ex validationExhausted
	if (!errors.As(err, &ex) && !contextFailure(err)) || len(facts) < 3 {
		return nil, err
	}
	// Three disjoint partitions; the three pairwise unions cover every pair,
	// including within each partition. Strictly smaller windows guarantee termination.
	a, b := len(facts)/3, 2*len(facts)/3
	parts := [][]indexedFact{facts[:a], facts[a:b], facts[b:]}
	out := []Conflict{}
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		for j := i + 1; j < 3; j++ {
			sub := append(append([]indexedFact{}, parts[i]...), parts[j]...)
			cs, e := reviewIndexed(call, role, topic, sub, remaining)
			if e != nil {
				return nil, e
			}
			for _, c := range cs {
				k := c.Key + "|" + strings.Join(c.Nodes, ",") + "|" + c.Reason
				if !seen[k] {
					seen[k] = true
					out = append(out, c)
				}
			}
		}
	}
	return out, nil
}
