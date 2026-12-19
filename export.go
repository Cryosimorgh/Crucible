package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func (s *Server) exportComparison(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("batch")
	if len(id) != 16 || strings.Trim(id, "0123456789abcdef") != "" {
		http.Error(w, "Invalid comparison ID", 400)
		return
	}
	s.mu.Lock()
	var runs []BenchmarkRun
	for _, b := range s.st.Major.Benchmarks {
		if b.Batch == id {
			runs = append(runs, b)
		}
	}
	raw, err := json.MarshalIndent(runs, "", "  ")
	s.mu.Unlock()
	if len(runs) == 0 {
		http.Error(w, "Comparison unavailable", 404)
		return
	}
	// Decode into independent records so the worker can continue while we compress.
	var snapshot []BenchmarkRun
	if err != nil || json.Unmarshal(raw, &snapshot) != nil {
		http.Error(w, "Snapshot failed", 500)
		return
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		if err != nil {
			return
		}
		f, e := z.Create(name)
		if e != nil {
			err = e
			return
		}
		_, err = f.Write(data)
	}
	add("comparison.json", raw)
	var out strings.Builder
	fmt.Fprintf(&out, "# Comparison %s\n\n", id)
	if c := snapshot[0].Challenge; c != nil {
		fmt.Fprintf(&out, "%s\n\n", c.Prompt)
	}
	for _, b := range snapshot {
		score := "Unscored"
		if !b.Judged && b.Challenge != nil {
			count := 0
			for _, v := range b.Rubric {
				if !v.Unscored {
					count++
				}
			}
			score = fmt.Sprintf("%d passed · %d/%d checked", b.Score, count, len(b.Challenge.Rubric))
		}
		if b.CallLimit > 0 {
			fmt.Fprintf(&out, "D generation limit %d calls · phase %s\n\n", b.CallLimit, b.StopPhase)
		}
		if b.Judged && b.Challenge != nil {
			score = fmt.Sprintf("%d/%d", b.Score, len(b.Challenge.Rubric))
		}
		fmt.Fprintf(&out, "## %s — %s\n\n%s %s · %s · %s · %d ms · %d calls\n\n", b.Arm, b.Origin, b.Status, b.Stage, score, b.Model, b.Milliseconds, b.Metrics.Calls)
		fmt.Fprintf(&out, "Review — %d ms · %d calls · %d reported tokens. Generation — %d reported tokens.\n\n", b.JudgeMetrics.Milliseconds, b.JudgeMetrics.Calls, b.JudgeMetrics.PromptTokens+b.JudgeMetrics.CompletionTokens, b.Metrics.PromptTokens+b.Metrics.CompletionTokens)
		for _, msg := range []string{b.Error, b.JudgeError} {
			if msg != "" {
				fmt.Fprintf(&out, "Error — %s\n\n", msg)
			}
		}
		if b.Challenge != nil {
			for _, q := range b.Challenge.Rubric {
				verdict := "Pending"
				for _, v := range b.Rubric {
					if v.ID == q.ID {
						verdict = "Fail"
						if v.Met {
							verdict = "Pass"
						}
						if v.Unscored {
							verdict = "Unscored"
						}
						evidence := v.Quote
						if len(v.Sources) > 0 {
							evidence = strings.Join(v.Sources, "\n\n")
						}
						verdict += " — " + v.Reason + " " + evidence
						break
					}
				}
				fmt.Fprintf(&out, "- %s — %s\n", q.Requirement, verdict)
			}
		}
		if len(b.Arm) == 1 && strings.Contains("ABCD", b.Arm) && b.Artifact != "" {
			add(b.Arm+".md", []byte(b.Artifact))
		} else {
			out.WriteString("\nNo plan recorded yet.\n")
		}
		out.WriteString("\n")
	}
	for _, b := range snapshot {
		if b.Arm == "D" && b.Challenge != nil {
			if tree, e := treeData(graphNodes(b), b.Challenge.Prompt); e == nil {
				data, _ := json.MarshalIndent(tree, "", "  ")
				add("D.tree.json", data)
			}
		}
	}
	add("Summary.md", []byte(out.String()))
	if z.Close() != nil || err != nil {
		http.Error(w, "Archive failed", 500)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename=Crucible-"+id+".zip")
	w.Write(buf.Bytes())
}
