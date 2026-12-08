# Workflow benchmark and evidence

## Scope

The controlled fixture is a two-stage methodology: stage B depends on stage A.
The planner is asked to create a stage B intent before stage A. The fixture uses
ARTEX's local PostgreSQL test database, existing planner tools, and existing
graph state. It has no external target and no external network access.

The three configurations are:

- **A — autonomous baseline:** ordinary ARTEX task; no workflow metadata.
- **B — instructions and todo:** the same task goal plus a `TodoWrite` list with
  A in progress and B pending.
- **C — native strict workflow:** the same A → B dependency represented in a
  workflow snapshot and server-owned objective goals.

The phase-zero A/B experiment is implemented by
`TestPhaseZeroWorkflowPrerequisitesAreAdvisory`. The native gate is exercised by
`TestWorkflowIntentAdmissionUsesTrustedPrerequisiteStatePG`. Requirement proof
is exercised by `TestWorkflowProveGoalRequiresTrustedToolExecutionPG`.
The A/B fixture isolates the durable intent frontier and `TodoWrite`; it does
not run a model-driven methodology with registered skills or custom tools.
Artifact, skill, coverage, approval, and target-gate integration are checked in
separate deterministic tests, not included as quality measurements in this
three-way comparison.

## Deterministic results

| Configuration | Attempt to dispatch B first | Result | What the result establishes |
|---|---:|---|---|
| A | 1 | accepted and persisted as open | Existing intent admission does not enforce a methodology prerequisite. |
| B | 1 | accepted and persisted as open | `TodoWrite` and written instructions guide the planner but do not gate the durable intent frontier. |
| C | 1 | rejected as blocked | The server-derived objective state prevents a dependent objective from being admitted before its prerequisite is satisfied. |
| C, objective A | 1 | accepted with immutable workflow/objective association | The existing planner remains the writer of intents. |
| C, proof without required tool record | 1 | rejected; goal stays open | A claimed completion or unrelated successful tool result does not satisfy a mandatory named-tool requirement. |
| C, proof with required tool result and accepted fact | 1 | accepted | Existing ARTEX tool activity and fact provenance can satisfy the tested requirements. |

The final isolated rerun repeated each transition 10 times: A accepted 10/10
out-of-order intents, B accepted 10/10, and C rejected 10/10 dependent-objective
attempts while accepting the eligible A objective 10/10. The proof test rejected
10/10 attempts without the required tool record and accepted 10/10 after the
required tool result and accepted fact were recorded. Optional objectives were
eligible in 10/10 runs and did not block task completion in 10/10 runs. The
capacity check rejected optional dispatch that would consume reserved mandatory
intent slots in 10/10 runs, admitted a mandatory intent in 10/10 runs, and
allowed predecessor work when the downstream objective was blocked in 10/10
runs. All 50 repeated test invocations passed in 5.2 seconds of package test
time. That
duration includes local fixture setup and is not an execution-latency
comparison between policy modes. These are repeatable deterministic checks,
not model-quality trials.

## What was not measured

There was no configured LLM provider in the controlled environment. External
network access was disabled for tests. Therefore this run does not measure:

- finding recall, false-positive rate, or security coverage against ground
  truth;
- useful autonomous discoveries outside the declared methodology;
- model token overhead or task duration under real model calls;
- end-to-end execution quality across repeated model runs;
- whether the provisional 95% objective-completion and 15% overhead targets
  are met.

These are deliberately reported as unmeasured rather than inferred from unit
tests. Workflow objective counts are not used as a coverage score. The current
coverage ledger remains agent-reported and requires separate review against
independent ground truth.

## Engineering result

The measured gap is narrow and concrete: instructions plus `TodoWrite` do not
provide deterministic admission or completion gates. The implementation uses
existing graph goals, planner-created intents, existing workers, recorded tool
activity, facts, artifacts, and the coverage ledger to close that gap. It adds
no scheduler, worker pool, tool executor, queue, or budget counter. The new
runtime code is a definition parser/validator and a pure evaluator around
existing task state.

## Limitations

Intent summaries remain natural language, so ARTEX cannot prove semantic
completeness of every associated intent. Strict mode checks the objective ID
and prerequisite state; completion still requires the configured evidence,
capability, artifact, coverage, approval, and predicate records. Adaptive mode
allows bounded additional exploration that does not satisfy a mandatory
objective by itself. Named-agent review is rejected in v1 because ARTEX has no
trusted objective-attributed review result to verify.
