package main

import (
	_ "embed"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

//go:embed graph.html
var graphPage string

// Adapted from Archify tree structure checks, tt-a1i/archify 37d174b.
// The graph keeps trace dependencies separate from the single-parent hierarchy.
type treeItem struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Parent string `json:"parent,omitempty"`
	Sub    string `json:"sublabel,omitempty"`
}
type archTree struct {
	Version int               `json:"schema_version"`
	Kind    string            `json:"diagram_type"`
	Meta    map[string]string `json:"meta"`
	Nodes   []treeItem        `json:"nodes"`
}

func treeData(nodes []Node, title string) (archTree, error) {
	if title == "" {
		title = "Project plan"
	}
	tree := archTree{1, "tree", map[string]string{"title": title}, nil}
	parents := map[string]string{}
	roots := 0
	for _, n := range nodes {
		if _, ok := parents[n.ID]; ok || n.ID == "" {
			return tree, errors.New("duplicate or empty node ID")
		}
		parents[n.ID] = n.Parent
		if n.Parent == "" {
			roots++
		}
		label := strings.TrimSpace(n.Title)
		if label == "" {
			label = n.ID
		}
		tree.Nodes = append(tree.Nodes, treeItem{n.ID, label, n.Parent, n.Status})
	}
	if roots != 1 {
		return tree, errors.New("expected one root")
	}
	done := map[string]bool{}
	for id := range parents {
		trail := map[string]bool{}
		for id != "" && !done[id] {
			if trail[id] {
				return tree, errors.New("cycle at " + id)
			}
			trail[id] = true
			p, ok := parents[id]
			if !ok {
				return tree, errors.New("missing parent " + id)
			}
			id = p
		}
		for v := range trail {
			done[v] = true
		}
	}
	return tree, nil
}

var legacyHeading = regexp.MustCompile(`(?m)^(N[0-9]+) (branch|decision)\r?\n([^\r\n]+)`)

func graphNodes(v BenchmarkRun) []Node {
	if len(v.PlanNodes) > 0 {
		return v.PlanNodes
	}
	if v.Arm != "D" {
		return nil
	}
	matches := legacyHeading.FindAllStringSubmatchIndex(v.Artifact, -1)
	if len(matches) == 0 {
		return nil
	}
	nodes := []Node{{ID: "snapshot", Title: "Saved sections · original links unavailable", Status: "snapshot", Kind: "index"}}
	for i, m := range matches {
		end := len(v.Artifact)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		nodes = append(nodes, Node{ID: v.Artifact[m[2]:m[3]], Kind: v.Artifact[m[4]:m[5]], Title: v.Artifact[m[6]:m[7]], Description: strings.TrimSpace(v.Artifact[m[1]:end]), Parent: "snapshot", Status: "snapshot"})
	}
	return nodes
}
func (s *Server) graphData(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns, title, tr, res := s.st.Nodes, s.st.Topic, s.st.Major.Trace, s.st.Major.Research
	inputs := lessons(s.st, title)
	if id := r.URL.Query().Get("run"); id != "" {
		i := s.benchmarkIndexLocked(id)
		if i < 0 {
			http.Error(w, "Unknown run", 404)
			return
		}
		v := s.st.Major.Benchmarks[i]
		ns, tr, res, inputs = graphNodes(v), v.Trace, v.Research, v.Inputs
		if v.Challenge != nil {
			title = v.Challenge.Prompt
		}
	}
	if r.URL.Query().Get("format") == "tree" {
		tree, err := treeData(ns, title)
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename=Crucible.tree.json")
		writeJSON(w, tree)
		return
	}
	writeJSON(w, map[string]any{"nodes": ns, "title": title, "trace": tr, "research": res, "lessons": inputs})
}
