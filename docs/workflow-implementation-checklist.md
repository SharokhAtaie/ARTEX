# Workflow implementation checklist

This checklist is updated as each phase is completed and verified.

- [x] Inspect Git status, diff, untracked files, branches, and recent history;
      preserve the clean baseline and distinguish existing finding workflows.
- [x] Read README, architecture notes, RSI contract, and contributor guidance.
- [x] Trace planner, intent, worker, evidence, coverage, task-template, lifecycle,
      and API integration points.
- [x] Run a phase-zero synthetic fixture demonstrating that workflow ordering
      is not enforced by the existing `add_intent` path.
- [x] Record phase-zero findings and design in `docs/workflow-design-analysis.md`.
- [x] Implement versioned Workflow definition parsing, validation, YAML/JSON
      import/export, typed inputs, bounded predicates, and DAG/mapping checks;
      package tests pass.
- [x] Persist reusable definitions in the existing task-template table and
      snapshot workflow/input/policy versions on tasks; secret inputs use the
      existing AES-GCM helper.
- [x] Integrate durable objective identity with planner context and intent
      admission and worker-start revalidation; the planner remains the sole
      intent generator.
- [x] Evaluate prerequisites and completion from graph goals, activity, facts,
      artifacts, skill usage, coverage records, and operator decisions; gate
      workflow-owned goal completion.
- [x] Integrate task-confined artifact validation/handoffs, evidence, coverage,
      worker-issued artifact receipts, strict objective capability filters,
      capability visibility checks, operator waivers, and incomplete outcomes.
- [x] Add authenticated Workflow CRUD, import/export/validation, Auto platform
      tools, and task workflow status/waiver APIs.
- [x] Add the native Workflows UI, task-create selection, and active-task status;
      production static build and frontend typecheck pass.
- [x] Integrate Auto management tools through the existing platform tool
      registry; creation is draft-only and publication uses the shared validator.
- [x] Add definition, planner, enforcement, API, artifact, approval, coverage,
      phase-zero, Auto, and frontend regression coverage. Focused workflow Go
      suites cover prerequisite revalidation, trusted worker output receipts,
      strict tool/skill capability filters, and target-gate preservation;
      frontend reducer/i18n tests pass.
- [x] Benchmark deterministic baseline, instructions/todos, and native gates;
      record sample size and explicitly mark model quality/cost measures as
      unmeasured because no LLM provider was configured.
- [x] Review architecture, docs, migration, and production frontend build; no
      duplicate execution, scheduling, budget, or artifact subsystem was added.

## Verification limits

- The complete `go test ./...` run was attempted. The run had failures only in
  `agent` and `server`; all other packages passed. The broad server package run
  is not green in the restricted container because root/capability-dependent
  tests cannot perform their expected filesystem operations, the host Python
  3.10 lacks the `-P` option used by existing tests, and one sweep handoff
  timing test failed. The run also caught an error-message regression in
  `TestGoalMetRefusesWhileGoalsOpen`; that was corrected and the test passes in
  the focused rerun. The new host-tool target-gate assertion found and prompted
  a fix; it passes in the focused rerun.
- A live-model end-to-end benchmark, target finding recall/false-positive
  comparison, token/runtime overhead, and the provisional completion targets
  were not measured. See `workflow-benchmark.md`.
- Frontend controls are typechecked and production-built; automated UI coverage
  currently tests the task-create reducer rather than browser-level editor flows.
- Race detection was not run; the isolated build image has no C compiler for
  Go's race runtime. Focused planner/DB/server tests and `go vet` passed.
- Mandatory named-agent reviews are deliberately rejected by schema validation
  until the existing task execution path has an attributable trusted review
  record. This is a declared v1 capability gap against the full requested
  acceptance list.
