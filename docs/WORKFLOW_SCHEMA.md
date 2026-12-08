# Workflow schema v1

Workflow definitions use `api_version: artex/workflow/v1`. Import and export
support YAML and JSON. The parser rejects unknown fields, duplicate object
keys, YAML anchors/aliases, multiple YAML documents, and inputs larger than
512 KiB.

The schema is a bounded ARTEX-specific subset. It is not an executable
workflow language and does not create tasks, intents, workers, tools, or
permissions.

## Example

This example reviews source files supplied in an authorized ARTEX task. It
uses existing `Read`, `Write`, and `record_fact` tools and a task-confined
artifact handoff. Capability validation checks that required tools are present
and visible to the existing worker.

```yaml
api_version: artex/workflow/v1
schema_version: 1
id: source-review
name: Evidence-based source review
description: Inventory the supplied source and record a verified review
goal: "[targetless] Review the supplied source files and record the evidence for each required stage of the methodology"
version: 1.0.0
enabled: true
tags: [source, review]

inputs:
  type: object
  required: [source_directory]
  properties:
    source_directory:
      type: string
      description: Task workspace path containing the supplied authorized source
    analysis_depth:
      type: string
      enum: [standard, comprehensive]
      default: comprehensive
    operator_token:
      type: string
      secret: true

policy:
  mode: adaptive
  allow_additional_intents: true

resources:
  max_intents: 80
  max_artifact_bytes: 8388608

objectives:
  - id: inventory
    name: Inventory the source
    required: true
    instructions: Read the approved source directory and write a JSON manifest to manifest.json in this intent's work directory.
    capabilities:
      tools: [Read, Write]
      required_tools: [Write]
    outputs:
      manifest:
        artifact: manifest.json
        schema:
          type: object
          required: [files]
          properties:
            files:
              type: array
              items: {type: string}

  - id: review
    name: Review the inventory
    required: true
    depends_on: [inventory]
    instructions: Retrieve the manifest with read_workflow_output, review the listed files, then record a verified fact with source tool_output.
    capabilities:
      tools: [record_fact]
      required_tools: [record_fact]
    inputs:
      manifest: "${{ objectives.inventory.outputs.manifest }}"
      depth: "${{ inputs.analysis_depth }}"
      source: "${{ inputs.source_directory }}"
    completion:
      type: fact_exists
      source: tool_output
      contains: reviewed manifest
```

`operator_token` is stored encrypted and redacted from model context. Secret
input fields cannot be mapped into objective inputs in v1. Use ARTEX's existing
task credential or encrypted custom-tool configuration facilities when a
worker must use a secret.

## Definition fields

| Field | Type | Rule |
|---|---|---|
| `api_version` | string | Must equal `artex/workflow/v1`. |
| `schema_version` | integer | Omitted or `1`. |
| `id` | string | Unique lower-case ID using letters, digits, `_`, or `-`; immutable after save. |
| `name` | string | Required, at most 120 characters. |
| `description` | string | Required, at most 16,000 characters in storage. |
| `goal` | string | Optional default task goal; the task-create API still applies its normal goal validation. |
| `version` | string | Numeric semantic version, such as `1.0.0`. Active tasks keep the exact versioned definition snapshot. |
| `tags`, `category` | string/list | Search and organization metadata. |
| `enabled` | boolean | Disabled definitions are drafts and cannot be attached to a task. |
| `inputs` | object schema | Optional typed task inputs. Unknown fields and wrong values are rejected. |
| `policy` | object | `mode` is `adaptive` or `strict`; optional `allow_additional_intents`. |
| `resources` | object | `max_intents` defaults to 100 and is capped at 1,000; `max_artifact_bytes` defaults to 8 MiB and is capped at 64 MiB. |
| `objectives` | list | 1–128 objective definitions with unique IDs. |

`max_intents` must allow at least one intent per mandatory objective. Validation
uses the definition's total mandatory count, including conditionally applicable
objectives, so a conditional workflow may need a higher cap than one particular
input set would use. The cap bounds total planner intents; it does not promise
that every objective needs exactly one intent.

## Input schema subset

Supported schema types are `object`, `array`, `string`, `number`, `integer`,
and `boolean`. Supported keywords are `description`, `required`, `properties`,
`items`, `enum`, `default`, and `secret`. Nesting is capped at eight levels;
arrays are capped at 256 items and strings at 4,000 characters. Objects reject
undeclared fields.

Secret values are encrypted before persistence. They can be used by
input-dependent conditions and numeric/value predicates inside ARTEX, but a
secret value cannot appear in a worker input mapping or model prompt.

## Objectives

Each objective has `id`, `name`, optional `description` and `instructions`,
`required` (default true), `depends_on`, an input-only applicability predicate
`when`, capabilities, input mappings, output definitions, a completion
predicate, failure behavior, and optional operator approval.

Every applicable objective becomes a server-owned graph goal when a task is
created. Optional objectives are eligible for planner dispatch and can be
completed with the same evidence checks, but they do not block task completion.
A condition that evaluates false from the validated task inputs marks that
objective `not_applicable` and does not create an open goal. Objective
dependencies are acyclic. Referenced objective outputs must be declared and
their producer must appear in `depends_on`.

Capabilities may list advisory `tools`, `skills`, `agents`, `mcp_servers`, and
`mcp_tools`, and mandatory `required_tools` and `required_skills`. The
capability validator checks the current registries and worker visibility.
Mandatory tool use is proven by ARTEX `tool_result` activity associated with an
intent bearing the objective ID. Mandatory skill use is proven by the existing
`skill_usage` ledger for that objective's intents. Required named-agent review
is rejected in v1 because ARTEX has no existing objective-attributed review
record that the evaluator can verify. Agent preferences remain advisory.

`outputs` is a map from output name to `{artifact, schema?}`. Artifact paths
must be relative, traversal-free, and reside in the associated intent's
existing ARTEX work directory. If `schema` is present, ARTEX validates JSON
against the supported schema subset without applying defaults to missing file
fields. Artifact contents are not automatically copied into planner or worker
context.

## Input references

Objective `inputs` maps argument names to one of these references:

```text
${{ inputs.name }}
${{ inputs.name.nested_property }}
${{ objectives.objective_id.outputs.output_name }}
${{ objectives.objective_id.outputs.output_name.nested_property }}
${{ task.workspace }}
${{ task.description }}
${{ task.goal }}
```

Nested references are validated against the declared input or output schema.
Artifact references resolve to the producer's task-local file path and remain
references in context. `read_workflow_output` accepts a declared prerequisite
objective and output name, with an optional JSON Pointer and byte bound. It
does not accept an arbitrary path.

## Completion predicates

The restricted predicate language supports:

```yaml
{type: objective_completed, objective_id: inventory}
{type: fact_exists, source: tool_output, contains: "reviewed manifest"}
{type: artifact_exists, artifact: "${{ objectives.inventory.outputs.manifest }}"}
{type: tool_execution_succeeded, tool: Write}
{type: coverage_record_exists, surface: /api, risk_area: xss, outcome: needs_follow_up}
{type: operator_approved, decision: "approved as requested"}
{type: value_equals, reference: "${{ inputs.analysis_depth }}", value: comprehensive}
{type: number_compare, reference: "${{ inputs.port }}", operator: gte, value: 1}
{type: and, children: [{type: fact_exists, source: tool_output}, {type: artifact_exists, artifact: "${{ objectives.inventory.outputs.manifest }}"}]}
{type: or, children: [{type: value_equals, reference: "${{ inputs.mode }}", value: standard}, {type: value_equals, reference: "${{ inputs.mode }}", value: comprehensive}]}
{type: not, children: [{type: value_equals, reference: "${{ inputs.skip }}", value: true}]}
```

Logical nodes are limited to 16 children and eight levels. Numeric comparisons
require numeric typed values. There is no arbitrary expression evaluation,
scripting, shell, or `eval`.

`fact_exists` only accepts facts that ARTEX can re-verify against a task-local
tool-result or actual operator message, with observed confidence. `coverage_record_exists`
requires a linked ledger row with evidence and reason; it does not prove that
the target was exhaustively covered.

An operator approval requires the existing `ask_operator` path and a verified
operator-input fact whose summary and evidence exactly match the configured
decision text. Because ARTEX's existing evidence gate requires a substantive
quote, the decision text must be at least 12 characters. Platform-level target
and tool approvals remain separate and cannot be waived by a Workflow.
