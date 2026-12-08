# Workflow design analysis

Status: architecture and phase-zero analysis against `4dc6f33f`; implementation
and verification details are summarized in `WORKFLOWS.md` and
`workflow-benchmark.md`.

## Previous implementation recovery

The checkout began clean on `main` at `4dc6f33f`, matching `origin/main`:
there were no staged or unstaged changes and no untracked files. The recent
history contains no methodology Workflow engine. History does contain the
existing task-template work (`bdeafdc9`) and task/finding API work
(`0cb55d2b`), while the current `finding_workflow.go` is specifically for
binding and reviewing finding traffic evidence. Those are existing ARTEX
features, not a prior workflow scheduler. They are preserved and will not be
replaced. No scheduler, worker, executor, or lifecycle code from a previous
attempt was present to remove.

Repository guidance read: `README.md`, `docs/ARCHITECTURE.md`, `RSI.md`, and
`CONTRIBUTING.md`. `docs/ARCHITECTURE.md` records ADR-001 through ADR-003;
there is no separate ADR directory in this checkout. New persistence must use
an additive numbered migration and released migrations must not be edited.
Harness changes must follow the measurement and adoption contract in `RSI.md`.
Contributing guidance calls for small reviews of security, concurrency, and DB
changes.

## Existing components that can be reused

- `server.Engine.Run` owns one planner loop and the configured worker loops per
  task. `plannerLoop` is the only autonomous route to `Planner.Plan`; workers
  claim graph intents through `claimNext` and execute them through
  `runIntent`/`Worker.Execute`.
- Planner `add_intent` writes durable intent nodes through
  `ToolSet.addOneIntent` and the exploration graph. Intents already retain
  lineage, asset anchors, schedules, capability annotations, and claim state.
- `prove_goal` is the normal goal-completion boundary. It checks same-task
  evidence provenance; findings need verified bound traffic, and facts need
  accepted provenance. `Engine.plannerLoop` persists task completion only after
  `Planner.Plan` reports all goals met. Timeout, pause, failure, and cancellation
  remain separate lifecycle outcomes.
- `report_planning_wait` validates that cited prerequisites are real nodes in
  the same task and records planner recovery state. It does not gate intent
  admission.
- Tool execution is recorded as paired `tool_use` / `tool_result` activity
  associated with the running intent. Existing guard hooks, approval, target
  validation, pinned dialing, sandboxing, egress, and budget paths wrap worker
  execution.
- Agent capability visibility already controls tools, skills, and MCPs. Skills
  can reveal skill-gated MCP tools; selecting a capability must not bypass
  those bindings.
- Findings and facts retain graph provenance. The existing coverage ledger
  records agent-reported outcomes and a history; asset test coverage is a
  separate machine-observed view. Neither ledger presence nor objective counts
  should be presented as complete investigation coverage.
- `task_templates` already persists reusable descriptions, goals, categories,
  and task-level interception rules. Task creation snapshots its options into
  the task/exploration. A workflow can reuse that authoring and task-create
  path, with a separate immutable snapshot on the task.
- `ask_operator`, side-question sessions, approval records, task activity, task
  workspaces, SSE activity, task archives, and the Auto platform tools provide
  the existing human, artifact, event, and management surfaces to integrate.

## Phase zero: controlled baseline

`TestPhaseZeroWorkflowPrerequisitesAreAdvisory` in
`agent/workflow_phase0_test.go` uses a synthetic exploration and calls the
existing planner `add_intent` tool with a request to execute stage B before
stage A. It compares ordinary autonomous planning with a populated existing
`TodoWrite` list containing stage A as in progress and stage B as pending. The
first run skipped because this checkout had no PostgreSQL DSN. I then started a
disposable local PostgreSQL 18 container and reran the initial fixture; the
out-of-order intent was persisted as open. The finalized autonomous and
instructions-plus-todo cases were later repeated 10 times each in the isolated
test environment; both accepted the out-of-order intent every time. This
confirms that the current task's durable frontier accepts work without
consulting the planner's todo scratchpad or checking a workflow prerequisite.

The code explains the result: `Planner.todoFor` keeps a `norma` `TodoStore` in
an in-memory map keyed by exploration ID. The store survives planner wake-ups
while that planner instance lives, but it is not PostgreSQL-backed and is lost
on process restart. The planner prompt asks the model to honor todo
prerequisites, while `add_intent` and `claimNext` do not read that list.
Therefore the existing primitives can express a suggested ordered method, but
cannot durably or deterministically enforce its stage ordering, required tool
execution, or completion conditions.

The existing evidence path can reject unsupported task-goal completion, but it
cannot distinguish a workflow objective from a task goal or check objective-
specific requirements. A model-created `record_coverage` entry is validated
and retained, but its existence alone is not independent proof that coverage
is complete. ARTEX has task workspaces and code-owned intermediate-artifact
instructions, but no first-class typed artifact registry with objective
provenance and schema validation.

## Missing capabilities

1. A versioned workflow definition and strict structural validation, including
   dependency-cycle and reference checks.
2. Immutable workflow and input snapshots attached to tasks.
3. Durable objective identity that survives model context changes and restart.
4. Deterministic prerequisite status and a checked intent association; current
   todos are advisory and not an admission control.
5. Objective-specific evidence/requirement evaluation at `prove_goal` and the
   task terminal boundary.
6. A trusted artifact-registration/provenance convention that builds on the
   existing per-task workspace rather than storing artifact bytes again.
7. Compact workflow state in planner context, workflow status in task DTOs/SSE,
   and native authoring/task-selection controls.

## Proposed integration points

- Reuse task-template persistence and UI conventions for reusable Workflow
  definitions, but keep the user-facing section and API named Workflows.
- Snapshot a validated definition and typed inputs when `CreateTaskWithOptions`
  commits the existing task. Materialize each applicable objective as an
  existing graph goal with server-owned identity; existing task completion
  checks require ordinary and mandatory workflow goals but ignore optional goals.
- Add workflow context to `Planner.Plan` as a compact, nonce-framed data block.
  Extend the existing `add_intent` tool schema with objective association and
  validate that association against server-derived eligible objective state.
  Strict mode rejects unassociated intents; adaptive mode allows additional
  intents subject to the existing scope and admission path.
- Derive objective status from the task snapshot, graph goals/intents, activity,
  evidence, existing artifact/workspace facilities, coverage ledger, and real
  operator interactions. Do not dispatch intents or run tools in the evaluator.
- Gate workflow-owned `prove_goal` calls against the deterministic evaluator.
  Keep task completion, cancellation, timeout, pause, and deletion in the
  existing lifecycle. An incomplete workflow may end with the task's existing
  non-success terminal reason and must be displayed as unsatisfied.
- Use existing capability registries and visibility when validating and
  assembling the task. Workflow references describe requirements; they grant
  no capability or permission.
- Expose workflow status through the existing task API and activity/SSE path;
  add a Workflows area that calls those real APIs.

## Risks and limits

- Intent summaries are natural language. The application cannot reliably infer
  whether an unassociated adaptive intent semantically fulfills or bypasses an
  objective. Strict mode can require objective association, and workflow-owned
  goals can require trusted evidence, but semantic completeness remains a
  planner judgment. The UI and docs must state this boundary.
- The planner todo list is process-local. Workflow identity and progress must
  live in task/graph persistence; restart recovery must rely only on those
  durable records, not promise restoration of the todo scratchpad.
- Tool success is not objective success. Only paired ARTEX tool-result records
  can prove required tool invocation, and they still do not prove a finding or
  coverage claim.
- ARTEX's coverage ledger includes model-reported records. A requirement can
  verify the presence and linkage of a record, but cannot turn the record into
  independently verified target coverage.
- Workflow definitions and all referenced content are untrusted configuration.
  Capability checks, path confinement, bounded schemas, nonce-framed planner
  state, existing tool gates, and existing egress/sandbox constraints remain
  necessary.
- Task-goal completion has a direct-injected/no-goal branch. Each applicable
  objective gets a server-owned goal; mandatory objective state is also checked
  by the workflow evaluator at `goal_met`. A workflow with no applicable
  mandatory objectives is satisfied by definition, while optional goal nodes
  remain visible without holding the existing task terminal transition.
- Editing a reusable workflow must not change active tasks. The task snapshot
  and definition version must be stored atomically with task creation.

## Alternatives considered

- **A second workflow scheduler or worker pool:** rejected. It duplicates
  `plannerLoop`, intent claiming, lifecycle control, budgets, and execution
  permission paths, and violates the primary architectural invariants.
- **Task-template instructions and skills only:** rejected for mandatory
  requirements. Phase zero shows they do not gate the durable intent frontier
  or task completion.
- **Rely on planner todos as durable state:** rejected. They are a model-owned
  scratchpad in process memory, not authoritative state.
- **A new artifact byte store:** rejected. Existing task workspaces and graph
  references can hold artifacts; another store would duplicate retention,
  isolation, and archive behavior.
- **Treat successful intent completion or a checked todo as objective success:**
  rejected. Neither demonstrates evidence, capability use, output validation,
  or coverage.

## RSI / benchmark adoption note

The implementation will keep workflow requirements in runtime state and avoid
changing the editable planner/worker prompt bodies or code-owned security
tails. Any planner-context change will be a bounded, framed state summary. The
workflow benchmarks will compare the existing planner-only baseline, structured
instructions/todos, and deterministic workflow gates on the same synthetic
fixtures and budgets. Results and sample limitations will be recorded before
completion. This is not a harness self-modification or automatic adoption
loop.
