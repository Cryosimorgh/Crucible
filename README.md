# Crucible v0.23 · Parallel plan comparison

## Model setup

Open project settings, choose OpenAI-compatible or Ollama, and enter the base URL. Add a bearer API key if required. The model list refreshes automatically. Select a model or enter its ID manually, then save. Use HTTPS for remote providers. A key typed into the UI lives in server memory. For automatic startup set both CRUCIBLE_API_BASE and CRUCIBLE_API_KEY in the launch environment. Match the configured base URL exactly. Keep the server on loopback.

## Tools & memory

Adaptive routing is the default for Full D and regular project planning. Overall architecture gets an adversarial assessment followed by up to two council reviewers. Decisions can use three. Difficult or sensitive tasks get a challenge followed by one or two reviewers. Routine tasks get a focused review or skip council when explicit checks are present. Compatible siblings can share a request. Each needs its own valid verdict. The project map records routing reasons. The council limit excludes the adversarial assessment. Select Full council on every task for exhaustive review. Final verification gates still apply.

Shared knowledge, named skills and learned checks persist in the resources folder shown in Tools & memory. Shared checks capture common failure patterns from benchmarks. Disable shared memory to stop reading knowledge and checks and contributing new checks for that project. Earlier project history stays available. Skills and tools require separate project selection. Create a skill in the UI or place a SKILL.md under skills/<name>/ in that folder. Adaptive mode supplies enabled skills at the root and matches names on branches. Planning inputs are bounded and can be trimmed to fit context. They may reach your model provider.

To register a tool, create tools.json in the displayed folder, reload the page, enable the tool and save. Example for Linux with a locally installed checker.

```json
{
  "tools": [
    {"name":"interface-check","program":"/opt/checker","args":["--json"],"match":["interface","contract"]}
  ],
  "baselines": []
}
```

Use an absolute executable path and fixed arguments. On Windows use escaped backslashes in JSON. The program receives topic, task, gap and node as JSON on stdin. It has 12 seconds to write a short text result on stdout. Empty match lists run at the root. Programs run with your account permissions. Register only trusted programs. The model cannot supply executable paths or arguments.

For an approved online baseline add an object with task, url and hash to baselines. Use the task title, exact source URL and content_hash of the inspected research excerpt. A matching excerpt can exempt a low-risk completed task without an open gap from council review. Review references before pinning. A hash confirms excerpt identity only.

## Planner inputs and recovery

A and B remain controls in comparisons. C and D use the existing project's saved history for the same prompt. Run again to use new planning inputs. Retry review preserves the old plan. Reopen the original project to carry forward saved runs. Deleting the project deletes its local history. Merely downloading a comparison ZIP does not import it.

Open Planner inputs on a result to inspect lessons, query stages and source counts. The project map shows project lessons. The D result map shows inputs used for that attempt. The comparison JSON contains the records. Memory is reconstructed from previous runs and nested attempts, including older versions. It records failures, review gaps, tests, conflicts, diagnostics and a prior successful example. A matching project topic also contributes accepted revisions and trace gaps. A previous budget failure prompts more compact decomposition. Separate root reviewers and final verification gates remain. A previous queue error enables exclusive access to the shared model slots on new attempts. Manual in-batch retries keep normal scheduling.

Research follows the existing project policy. When enabled, C and D use up to 45 seconds for initial retrieval. Selected issue keywords can be sent to external search services. Keep research disabled for sensitive projects. Later critics, incomplete strategies, council blockers and contract repairs can trigger further lookups. Source excerpts are untrusted optional input and can be dropped to meet model context limits. Trace and rubric checks verify the actual artifact. They cannot use online evidence to fill missing work.

The native C runner receives an additional planning_context field through stdin. Its implementation must consume that field. The in-process C comparison and Full Crucible D consume inputs directly. The standalone VS Code extension is unchanged.

## Map

Open Plan map from the project header or Open plan map on D. Search by node ID or title, fold a branch, filter to pending reviews and approvals, and inspect findings and dependencies. For previous D exports lacking links, the viewer creates a flat index. Download Archify JSON from the map. The ZIP includes D.tree.json when the hierarchy validates. For offline rendering from the source distribution, extract the Archify package and run

    node archify/renderers/tree/render-tree.mjs D.tree.json D.html

Archify 3.3.5 from https://github.com/tt-a1i/archify at 37d174b93361eb1a90db1e454a6eab946ddf1bb7. The embedded viewer adapts the hierarchy checks, subtree measurement, placement and connector routing to a browser view with Crucible controls. The original renderer ships separately in the source archive. No Node installation is needed for the Crucible viewer. See third_party/archify for upstream license and notices.


## Recovering comparisons
Open the existing project and select an earlier comparison in the comparison picker. The picker lists locally saved batches. ZIP exports are not imported. Retry review rechecks only unresolved criteria on unchanged plans and retains earlier judgments. Review draft grades an existing timed-out D artifact separately. Drafts cannot win a comparison.

The three-request limit applies across generation and review. Each completed arm may start grading while other arms generate. Temporary failures receive up to two retries. Reviewers can cite longer spans. Invalid offsets send the source window for independent verification within the context budget. Partial results report passes and checked criteria separately.

D comparison generation allows 12 plus four model calls per difficulty point (1–10), default 24 when unknown. Ordinary project planning is unaffected. Generation stage totals and the stop phase are saved in comparison.json. A partial draft can be graded even if planning gates remain open.

## Running comparisons
In Compare plans, use Export everything (.zip) during or after a run. The archive contains the current batch only, including unfinished results, recorded reviews and metrics. Export again after completion for updated results. Treat model output as private.
Close the previous build. Launch Crucible and open http://127.0.0.1:8765 in your browser. Open a project, configure your endpoint and model, pause planning, then select A/B/C/D. Enter one prompt or load a benchmark. Tick any combination of A through D and select Run now. Retry a failed card while siblings run, or use Run again for a fresh attempt. Retry review preserves the generated plan. The original prompt, model, endpoint and policy are reused. Earlier attempts remain in comparison.json.

A uses a direct planning request. B asks for a structured plan. C reviews that structured approach with two separate critiques, a revision and a final consolidation pass. D runs the full Crucible engine with the project's policy. Individual native RimeForge B/C runs remain separate. Three built-in model requests can run concurrently across this process. External programs have their own limits. The fourth path starts when a slot opens. Each generation and review phase gets its own policy timeout. Review starts after all generation jobs finish.

The same configured model grades anonymous plan windows and combines numbered source ranges across windows. An unresolved criterion is marked unscored and remaining checks continue. Generation and review metrics are separate. Review time sums model request durations. A tie is reported when scores match. Incomplete or blocked runs prevent a winner. This measures plan quality only. Custom criteria are one per line (maximum 16). Use explicit requirements for best results. Exact preset prompts use the preset rubric unless overridden. The latest group appears side by side. Older artifacts remain in history.

Source checks with Go 1.23 or newer
    go test -race ./...
    go vet ./...
    go test -run 'TestParallelComparison|TestAllFourFinish' -v

# v0.16 targeted correction
- Fixed missing runTrace DOM element and duplicate trace ID, which stopped tools initialization.
- Added direct links to the seven existing workspaces; optional manual research is collapsed by default.
- Resolution decoder accepts textual, object-valued and array-valued assignments, preserving structured content. Existing target identity, length and transaction validation remain in force.
- Added regression tests for UI ID references and flexible assignments/checkpoint round trip.
- Go tests, race detector, and go vet passed. Browser navigation was blocked by environment policy and the alternative browser harness timed out; no browser interaction pass is claimed. The larger autonomous workflow overhaul and dedicated local efficacy/ablation runner are not completed in this patch.
- Close v0.15 before launching. Use same state location. Research remains opt-in via Policy.

---

# Crucible Preview v0.15

Standalone local planning workspace. Close older builds before launching. Back up your state file and its `.projects` directory first. Extract the platform ZIP, run `Crucible.exe` on Windows or `./Crucible` on Linux, and open http://127.0.0.1:8765. Existing projects are preserved; use the same state path, not Archive & replan. Re-enter session keys after restart or use the environment settings above.

## New tools
Open an existing project and choose **Research · Benchmarks · Tools** in its header. The project library has **Global planning policy**.

- **Research:** Enable in Policy. Automatically searches public GitHub repositories, retrieves README and a selected implementation source excerpt, searches Wikipedia, and optionally queries a user-configured SearXNG JSON endpoint and retrieves public documentation. Runs during planning, council review, revision, and selected repair/recovery stages. Sources, queries, licenses (where reported), errors and excerpts are persisted. Research is opt-in because selected project-derived queries leave the machine. No repository code is executed. SearXNG is required for general web search; no public search endpoint is silently chosen. No guarantee of result relevance or external service availability. External material is untrusted reference data, not instructions.
- **Traceability:** After contract validation, extracts explicit original requirements with exact quotes, maps implementation/test evidence to branches, checks dependencies, and independently reviews coverage. Missing evidence or inconsistent graphs do not pass. Resume an old reviewed draft to run this stage, or use Generate / refresh traceability. Tests described in a plan are not executed tests.
- **Revision:** Select a branch and request a specific change. The proposed revision is independently reviewed and staged. Approve or reject it. Accepted revisions preserve the previous specification and invalidate affected validation; Resume to revalidate. This is not a full arbitrary graph editor.
- **Implementation package:** JSON includes original requirements, source graph, approved decisions, evidence, traceability and dependency-ordered tasks. `planning_gates_passed` is only a planning gate; `implementation_verified` remains false. The implementation agent must actually build and run acceptance tests.
- **Benchmarks:** Frozen tic-tac-toe, Snake and chess prompts; A uses a direct raw model call, D runs the real Crucible engine in an isolated workspace. B/C run genuine externally configured RimeForge profiles or accept imported results. The benchmark logs prompt identity, model, endpoint digest, context budget, elapsed time, reported token usage, output artifact and manual interventions. Judge each artifact against the fixed rubric, with exact source quotations and an adversarial veto. Implementation test reports can be imported and are labeled as reported evidence, not independently executed by Crucible. Scores are model judgments, not proof of correctness. Provider sampling defaults and external profile configuration are not independently attested.
- **Context and diagnostics:** Optional input context is removed first when exceeding the configured byte budget; mandatory evidence is never silently truncated. Existing reconciliation partitioning remains active. Per-stage calls, provider-reported tokens, failures and timings are tracked. Large indivisible evidence and some oversized mandatory prompts can still block; this is not universal lossless context splitting or a tokenizer.
- **Self-improvement:** Generate a brief from saved failures, model metrics and benchmark results, then create a separate improvement-planning project. It never modifies its own executable or frozen benchmarks. Actual source inspection and implementation must be performed by a coding agent.

## Native B/C adapter protocol
The standalone program does not embed RimeForge. Set `CRUCIBLE_RIMEFORGE_B_RUNNER` and `CRUCIBLE_RIMEFORGE_C_RUNNER` to absolute paths of trusted executables that invoke your actual standard and enhanced RimeForge configurations. Each executable receives one JSON `NativeBenchmarkInput` object on stdin, including arm, case, exact prompt, prompt digest, endpoint, provider, model, endpoint digest, context bytes and timeout. The model key is supplied only as the `CRUCIBLE_BENCHMARK_API_KEY` environment variable. The runner must return one JSON `NativeBenchmarkOutput` object on stdout (see `benchmark.go` for the schema), with matching identity fields, version, artifact, milliseconds, metrics, manual interventions, status and optional error. Do not print credentials or logs to stdout. Use a trusted local runner; Crucible does not attest its reported profile. Alternatively import the output JSON in the benchmark workspace. B/C are not simulated when the runner is missing. A/D run directly using the existing model configuration. No native RimeForge runner is bundled because its actual installation and profile integration were not available for verification.

## Verification
47 top-level Go test groups pass, including 14 new v0.15 tests for retrieval, source inspection, opt-in and failure handling, context budgeting, global and project policy, traceability/grounding, stale handoff rejection, staged revision, benchmark identity/usage, adversarial scoring, isolated full-engine D, and improvement brief generation. `go test -race ./...` and `go vet ./...` pass. The tests use deterministic HTTP fixtures and simulated model responses; they do not establish live-model planning efficacy or real RimeForge A/B/C/D superiority. Windows is cross-compiled, not executed here. Browser verification timed out in this environment. Public research services and native runners have not been exercised live. This is an experimental standalone preview, not a GitHub/RimeForge repository release.
