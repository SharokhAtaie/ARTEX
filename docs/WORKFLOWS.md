# Workflows

Workflows are reusable methodology definitions attached to an existing ARTEX
task. They describe typed task inputs, mandatory and optional objectives,
dependencies, capability references, output files, approval checkpoints, and
typed completion predicates. ARTEX's existing planner still creates intents,
existing workers still execute them, and the task's existing lifecycle remains
authoritative.

## Architecture

An attached Workflow is snapshotted when the task is created. Each applicable
objective is represented by a server-created `goal` node in the task's
exploration graph. Optional objective goals remain visible and dispatchable,
but the existing task completion checks ignore them. The existing planner
receives a short framed state summary and associates generated intents with an objective using
`workflow_objective_id`. The existing worker claims and executes those intents.
Objective status is derived from the snapshot, graph, tool activities, verified
facts, skill-use ledger, coverage ledger, per-intent workspace files, and
operator interactions.

There is no workflow scheduler, workflow worker pool, alternate intent writer,
or tool executor. Workflow code evaluates definitions and requirements only.
`add_intent` admission, worker-start prerequisite revalidation, `prove_goal`,
and `goal_met` are the enforcement points; the evaluator never dispatches work.

ARTEX's existing `TodoWrite` list remains the planner's editable, in-memory
scratchpad across planning wake-ups; it is not durable across process restarts
and is not an enforcement boundary. Workflow requirements instead use the
immutable task snapshot and server-created graph goals, which are visible to
the same planner and checked by the existing intent and goal tools. This keeps
one source of truth for mandatory work without pretending the planner's
scratchpad is persistent storage.

Workflow definitions extend the existing `task_templates` persistence with a
record kind. An attached task gets one immutable `task_workflows` snapshot row.
Objective status is not duplicated in a second state table: goal state and
existing task records are the source of truth. Migration `0030_workflows.sql`
is additive and is applied by the normal `db.Open` startup migration path.

## Create and attach a Workflow

1. Open **Workflows** in the ARTEX navigation.
2. Select **New workflow**, enter a stable lower-case ID, name, description,
   numeric version such as `1.0.0`, and choose adaptive or strict behavior.
3. Add objectives. Configure dependencies, available and mandatory
   capabilities, input mappings, outputs, approval requirements, and
   completion predicates.
4. Validate and save the definition. Definitions start disabled unless enabled
   in the editor.
5. In **New task**, select an enabled Workflow, choose adaptive or strict
   execution, fill in its generated input fields, and create the task.

Import accepts YAML or JSON through the editor. Export produces YAML or JSON.
The Auto agent has `list_workflows`, `get_workflow`, `create_workflow`,
`update_workflow`, `validate_workflow`, `clone_workflow`, `publish_workflow`,
and `get_task_workflow_status` tools. Auto-created definitions are drafts. The
UI can disable a published Workflow before editing it; Auto updates published
definitions by cloning them into drafts first. All paths use the same parser,
capability checks, and definition validator as the UI.

## Definition and capability rules

The versioned `artex/workflow/v1` schema is strict. It rejects unknown fields,
duplicate IDs, missing/circular dependencies, bad input/output references,
path traversal in artifact names, unsupported predicates, oversized data, and
unbounded objective counts. See [WORKFLOW_SCHEMA.md](WORKFLOW_SCHEMA.md) for a
working definition and the supported predicate shapes.

Capability references are requests, never grants. Save and task attachment
check that referenced tools, skills, agents, MCP servers, and MCP tools still
exist, are enabled, and are visible to the existing worker where execution
requires them. A Workflow cannot change agent visibility, enable a tool,
unlock a skill-gated MCP, widen scope, relax approval gates, or change task
egress. If a capability is later removed, its mandatory usage requirement
stays unsatisfied and the planner receives the missing requirement.

Advisory capabilities are listed for the planner. Mandatory tool executions
must appear in ARTEX's recorded `tool_result` activity for an intent associated
with the objective. Mandatory skill use must appear in ARTEX's `skill_usage`
ledger for an associated intent. The model's prose alone cannot satisfy either
requirement.

## Policies and prerequisites

**Adaptive** is the default. The planner may add authorized exploratory
intents, subject to the Workflow's intent cap and the existing task scope,
permissions, and budgets. Additional intents are rejected when they would use
the intent slots reserved for outstanding mandatory objectives. Dispatching an
optional objective uses the same reservation check, so optional work cannot
consume the remaining first-intent slot for a mandatory objective. Mandatory
objective work can still use capacity needed to complete its own prerequisites;
the evaluator reserves slots for other eligible mandatory objectives while
allowing blocked dependent stages to wait for their prerequisites.

**Strict** rejects unassociated intents unless the definition explicitly
allows additional intents. Every objective-associated intent must refer to an
eligible objective. A model cannot make a blocked objective eligible by
claiming a dependency was completed. Eligibility comes from ARTEX's stored
goal, evidence, coverage, tool, skill, artifact, and operator records.
For strict objectives, the worker's existing task-visible tool set is further
narrowed to the objective's declared tools, skills, MCP servers, and MCP tools.
If strict mode explicitly allows unassociated additional intents, those workers
are narrowed to the union of capabilities declared by the Workflow objectives.
The strict planner keeps ARTEX's planning and evidence tools but does not get
WebFetch, web search, ad hoc shell tools, skills, MCP servers, or custom
execution tools; external work stays on objective-scoped worker intents.
ARTEX keeps the core fact/finding/coverage and objective-inspection tools
available for evidence handling. These filters only remove capabilities; the
normal tool registry, approval, target, sandbox, and egress checks still run.

The Workflow evaluator can verify the declared association and recorded
requirements. It cannot classify the natural-language semantics of every
intent. In adaptive mode, an unassociated intent is permitted when policy and
budget allow it; such work does not satisfy a mandatory objective. An
objective-associated but semantically irrelevant intent also does not by itself
satisfy completion predicates, required tools, output schemas, or evidence
requirements. The task's normal `prove_goal` evidence checks still apply.

## Inputs, outputs, and artifacts

Inputs use a restricted JSON Schema subset with object, array, string, number,
integer, boolean, required, enum, default, and nested properties. ARTEX rejects
undeclared fields and wrong types. Secret input values are encrypted at rest
with ARTEX's existing AES-GCM helper and are redacted from planner and worker
context. Secret values cannot currently be mapped into objective inputs; use
the existing task credential or encrypted custom-tool configuration facilities
for secrets that must be used by a worker.

Objective input mappings can reference workflow inputs, task description or
goal, the current task workspace, and declared outputs of a dependency. Large
outputs are not injected into model context. Workers use the read-only
`read_workflow_output` tool to retrieve a bounded byte range or JSON Pointer
from a validated dependency output. That tool accepts objective/output names,
not paths, and opens the artifact under its producing intent's task-confined
workspace.

Outputs are ordinary files in ARTEX's existing per-intent workspace, not a
second artifact store. A declared artifact must be a regular file beneath an
intent associated with the producer objective. After the existing worker run,
ARTEX records a path, size, and content hash receipt in the task's existing
activity ledger only when the worker created the output or changed its content.
The evaluator checks that receipt against the current file before accepting an
artifact, then validates the supported structured JSON schema. A file placed in
the workspace without a worker receipt, or modified afterward, does not satisfy
the requirement. ARTEX does not interpret arbitrary binary formats.

## Evidence, coverage, and completion

An intent finishing, a tool returning success, or a checklist item does not
complete an objective. `prove_goal` first applies ARTEX's existing same-task
evidence checks. It then verifies the Workflow objective's required tool and
skill records, output files and schemas, operator decision, and completion
predicate. If evidence or an artifact is later changed or removed, the next
status evaluation marks the objective incomplete again.

Coverage predicates check that a linked row exists in ARTEX's current coverage
ledger with its required evidence and reason. Those rows are agent-reported;
they do not independently prove complete target coverage. The task's separate
asset coverage view remains authoritative for machine-observed asset testing.
The Workflow tab never presents objective counts as a security coverage
percentage.

Completion predicates are a bounded typed expression tree: objective completed,
verified fact exists, artifact exists/schema validates, tool execution
succeeded, coverage record exists, operator approved, structured equality,
numeric comparison, AND, OR, and NOT. Arbitrary code, shell evaluation, and
`eval` are not supported. Mandatory named-agent review is not yet available:
ARTEX does not have an existing task-attributed review result that can be
verified, so definitions requesting mandatory agent reviews are rejected.
Agent preferences remain advisory.

## Human approval and waivers

An approval checkpoint uses the existing `ask_operator` interaction. Its
decision is satisfied only by a verified `operator_input` fact from that
objective's associated intent whose summary and evidence exactly match the
configured decision. The decision must be at least 12 characters so it can
meet the existing evidence quote threshold. A model cannot create the
operator activity.

An authenticated operator can explicitly waive an open mandatory objective in
the Workflow tab. ARTEX records the objective, operator identity, and reason as
an activity, then marks the existing goal node met in the same DB transaction.
The derived state displays it as **waived** with the recorded reason. A waiver
does not affect platform-level approval, target, sandbox, or egress gates.

Pause, resume, cancellation, timeout, drain, retry, and task termination still
use the existing engine. A task may terminate without satisfying a Workflow;
the task's normal terminal status and the Workflow's derived incomplete state
are both retained.

## Limits and troubleshooting

- Definition size is capped at 512 KiB, objective count at 128, intent count at
  1,000 by default, predicate/input nesting at 8, and artifacts at 8 MiB by
  default (up to 64 MiB).
- The planner's general TodoStore is process-local. Workflow objective IDs,
  intent tags, goals, evidence, and snapshots are durable; restart behavior does
  not depend on preserving planner todos.
- Workflow definitions store a current version string. Active tasks retain
  their immutable versioned snapshot; there is no separate definition revision
  history table.
- Artifact handoffs reference output paths and validate JSON using the declared
  subset. Unsupported formats or a missing output keep the objective
  incomplete.
- Skills must be visible to the ARTEX worker. MCP servers remain skill-gated
  when the existing agent assembly says they are skill-gated.
- Mandatory named-agent reviews are rejected as unsupported until a trusted
  objective-attributed review record exists.
- If a task shows `workflow_error`, fix the unreadable snapshot or encryption
  key configuration before resuming; the planner and worker runtime fail closed.

The workflow progress view reports method completion only. Use the existing
coverage and evidence views to assess investigation breadth, findings, and
known gaps. See [the controlled benchmark and its limits](workflow-benchmark.md)
for the phase-zero comparison with autonomous planning and instructions plus
`TodoWrite`.
