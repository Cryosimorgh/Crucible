package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Human-labelled regression from the actual v0.7 export and the v0.12 error
// screenshot. The provider is scripted; this is NOT a live-model benchmark.
func TestActualTimeoutConflictCoordinatedTransaction(t *testing.T) {
	for _, neverResolve := range []bool{false, true} {
		t.Run(fmt.Sprintf("persistent_failure_%v", neverResolve), func(t *testing.T) {
			raw, err := os.ReadFile("testdata/tictactoe-timeout.json")
			if err != nil {
				t.Fatal(err)
			}
			var nodes []Node
			if err = json.Unmarshal(raw, &nodes); err != nil {
				t.Fatal(err)
			}
			original := specDigest(nodes)
			// Existing extraction included an unscoped timeout key and conflated
			// production settings, retry attempts and the timeout test's acceptance.
			oldClaims := map[string][]Claim{
				"N0003": {{"timeout", "30s", "Set a default request timeout of 30 seconds."}},
				"N0007": {{"timeout", "5s", "client timeout of 5s"}},
			}
			conflicts := []Conflict{
				{"timeout", []string{"N0003", "N0007"}, "production timeout 30s vs test timeout 5s; distinguish scopes"},
				{"retry_count", []string{"N0003", "N0007"}, "retry once versus total timeout fallback duration"},
				{"test_count", []string{"N0007"}, "16 mandatory tests versus skippable timeout test"},
			}
			path := filepath.Join(t.TempDir(), "state.json")
			s := NewServer(path)
			s.st.Nodes = nodes
			s.st.Running = true
			s.st.Reconciliation = Reconciliation{Digest: original, Claims: oldClaims, Conflicts: conflicts, RepairWork: &RepairWork{Digest: original, Staged: map[string]Node{}, Cursor: 0}}
			var policies, issueAudits int
			restarted := false
			shared := "Production timeout 30s; SDK retries disabled; one application retry (two attempts total). Tests use a 2s per-call override; timeout test covers both attempts, <= 5s including overhead. All 16 tests mandatory, suite budget 10s, no skipping."
			call := func(sys, pr string, out any, validate func() error) error {
				var response any
				switch {
				case strings.Contains(sys, "Coordinated contract resolution architect"):
					policies++
					if !strings.Contains(pr, "N0003") || !strings.Contains(pr, "N0007") || !strings.Contains(pr, "test_count") || !strings.Contains(pr, "retry_count") {
						t.Fatal("related issues not coordinated")
					}
					if policies > 1 && !strings.Contains(pr, "Prior failure") {
						t.Fatal("missing reconsideration evidence")
					}
					response = Resolution{Policy: shared, Targets: map[string]string{"N0003": "Disable SDK retry; keep production timeout 30s; expose 2s test override; one retry.", "N0007": "Test two attempts, 2s override, all 16 tests mandatory, 10s total suite."}}
				case strings.Contains(sys, "Bounded contract repair engineer"):
					if !strings.Contains(pr, shared) {
						t.Fatal("local editor missing common policy")
					}
					src := strings.SplitN(pr, "SOURCE:\n", 2)[1]
					var edits []spanEdit
					if strings.Contains(src, "automatic retry/timeout support.") {
						edits = append(edits, spanEdit{"automatic retry/timeout support.", "timeout support; disable SDK retries (max_retries=0)."})
					}
					if strings.Contains(src, "Set a default request timeout of 30 seconds.") {
						edits = append(edits, spanEdit{"Set a default request timeout of 30 seconds.", "Production timeout defaults to 30 seconds; tests can override to 2 seconds. One application retry, two attempts total."})
					}
					// First strategy intentionally leaves the test node unrepaired. A generic
					// model's claim of completion must not publish a partially repaired graph.
					if policies > 1 && !neverResolve {
						if strings.Contains(src, "client timeout of 5s") {
							edits = append(edits, spanEdit{"client timeout of 5s). Assert get_move() returns within ~6s, returns legal move.", "test-only client timeout of 2s). Assert exactly two attempts and get_move() returns within 5s, returns legal move."})
						}
						if strings.Contains(src, "(except timeout test which takes ~6s; use marker to allow skipping)") {
							edits = append(edits, spanEdit{"(except timeout test which takes ~6s; use marker to allow skipping)", "including the mandatory timeout test; no skipping"})
						}
					}
					if edits == nil {
						edits = []spanEdit{}
					}
					response = map[string]any{"edits": edits}
				case strings.Contains(sys, "bounded repair preservation adversary"):
					if !strings.Contains(pr, "Do NOT reject because a peer node is still unedited") || strings.Contains(pr, "Conflict reports:") {
						t.Fatal("local reviewer still asked to judge incomplete peers")
					}
					response = map[string]any{"accept": true, "reason": "Local edits preserve obligations; cross-node verdict deferred."}
				case strings.Contains(sys, "Contract extractor"):
					source := strings.SplitN(pr, "SOURCE:\n", 2)[1]
					cs := []Claim{}
					for _, c := range []Claim{{"timeout.production.default", "30s", "Production timeout defaults to 30 seconds"}, {"timeout.test.override", "2s", "test-only client timeout of 2s"}, {"timeout.test.override", "5s", "client timeout of 5s"}, {"retry.total_attempts", "2", "two attempts total"}, {"retry.total_attempts", "2", "exactly two attempts"}, {"test.count", "16", "All 16 tests pass"}, {"test.skip", "true", "use marker to allow skipping"}, {"test.skip", "false", "no skipping"}} {
						if strings.Contains(source, c.Quote) {
							cs = append(cs, c)
						}
					}
					response = map[string]any{"claims": cs}
				case strings.Contains(sys, "coordinated transaction issue adversary"):
					issueAudits++
					start := strings.Index(pr, "Original issues (indexed in order): ") + len("Original issues (indexed in order): ")
					end := strings.Index(pr[start:], "\nShared resolution:")
					var issues []Conflict
					if end < 0 || json.Unmarshal([]byte(pr[start:start+end]), &issues) != nil {
						t.Fatal("invalid issue input")
					}
					valid := strings.Contains(pr, "test-only client timeout of 2s") && strings.Contains(pr, "no skipping") && strings.Contains(pr, "Production timeout defaults to 30 seconds")
					checks := []map[string]any{}
					for i := range issues {
						status := "resolved"
						reason := "Staged production and test settings, two attempts, mandatory test count align"
						if !valid {
							status = "unresolved"
							reason = "N0007 still requires a 5s test override or allows skipping; coordinate peer edits"
						}
						checks = append(checks, map[string]any{"index": i, "status": status, "reason": reason})
					}
					response = map[string]any{"checks": checks}
				default:
					response = map[string]any{"conflicts": []Conflict{}}
				}
				b, _ := json.Marshal(response)
				if e := json.Unmarshal(b, out); e != nil {
					return e
				}
				return validate()
			}
			for i := 0; i < 180; i++ {
				a := s.st.Reconciliation
				cur := append([]Node(nil), s.st.Nodes...)
				cont := s.repairPartitioned(cur, specDigest(cur), a, editableTargets(a.Conflicts, cur), "Tic-tac-toe local AI game", call, "")
				if !cont {
					break
				}
				if specDigest(s.st.Nodes) != original {
					t.Fatal("unvalidated candidate published")
				}
				if w := s.st.Reconciliation.RepairWork; w != nil && len(w.Staged) > 0 && !restarted {
					s = NewServer(path)
					s.st.Running = true
					restarted = true
					if s.st.Reconciliation.RepairWork == nil || len(s.st.Reconciliation.RepairWork.Staged) == 0 {
						t.Fatal("staged candidate lost after restart")
					}
				}
			}
			if neverResolve {
				if s.st.Reconciliation.Passed || specDigest(s.st.Nodes) != original || policies != maxRepairCycles || !strings.Contains(s.st.Error, "failed after 3 strategies") {
					t.Fatalf("expected persistent safe block: policies=%d err=%s", policies, s.st.Error)
				}
				return
			}
			if !s.st.Reconciliation.Passed || policies != 2 || issueAudits < 2 || !restarted {
				t.Fatalf("did not converge: policies=%d audits=%d restart=%v err=%s", policies, issueAudits, restarted, s.st.Error)
			}
			if !strings.Contains(specText(s.st.Nodes[1]), "including the mandatory timeout test; no skipping") || !strings.Contains(specText(s.st.Nodes[1]), "All 16 tests pass") {
				t.Fatal("lost mandatory tests")
			}
			if !strings.Contains(specText(s.st.Nodes[0]), "Production timeout defaults to 30 seconds") || len(s.st.Reconciliation.History) != 2 {
				t.Fatal("incomplete transaction or lost history")
			}
		})
	}
}

func TestCoordinationGroupingTransitiveAndNoReportInflation(t *testing.T) {
	cs := []Conflict{{"a", []string{"x", "y"}, "r1"}, {"b", []string{"z", "w"}, "r2"}, {"c", []string{"y", "z"}, "r3"}}
	if g := coordinationGroups(cs); len(g) != 1 || len(g[0].Conflicts) != 3 {
		t.Fatalf("related conflict groups split: %+v", g)
	}
	first := groupedConflicts([]Conflict{{"x", []string{"a", "b"}, "one"}, {"x", []string{"a", "b"}, "two"}})
	for i := 0; i < 10; i++ {
		first = groupedConflicts(append(first, first...))
	}
	if len(first) != 1 || first[0].Reason != "one\n--- report ---\ntwo" {
		t.Fatal(first)
	}
}
