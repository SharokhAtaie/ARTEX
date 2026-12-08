import type { WorkflowDefinition } from "@/lib/types";

// Starter methodology only. ARTEX task scope, target approval, credentials, and
// egress authorization remain separate and are never granted by this example.
export const jsReviewWorkflowExample: WorkflowDefinition = {
  api_version: "artex/workflow/v1",
  schema_version: 1,
  id: "js-review",
  name: "JavaScript asset and API review",
  description:
    "Inventory authorized JavaScript assets, extract API-like endpoints with a bounded regex, perform non-destructive checks, and report verified evidence.",
  goal: "Review JavaScript assets and API endpoints only for the target already authorized in this task.",
  version: "1.0.0",
  tags: ["javascript", "source-review", "api"],
  enabled: false,
  policy: { mode: "strict", allow_additional_intents: false },
  resources: { max_intents: 30, max_artifact_bytes: 8388608 },
  inputs: {
    type: "object",
    required: ["site_url"],
    properties: {
      site_url: {
        type: "string",
        description: "A site URL already inside this task's authorized scope.",
      },
      analysis_depth: {
        type: "string",
        enum: ["standard", "comprehensive"],
        default: "standard",
      },
      max_scripts: {
        type: "integer",
        enum: [25, 50, 100, 200],
        default: 100,
        description: "Maximum same-scope JavaScript assets to download in one inventory intent.",
      },
    },
  },
  objectives: [
    {
      id: "discover_and_extract",
      name: "Download JavaScript and extract API endpoints",
      required: true,
      instructions: [
        "Check that site_url is covered by this task's target scope before making requests. Workflow inputs do not grant target authorization.",
        "Fetch the authorized site's HTML through the existing ARTEX Bash/network path. Identify same-scope .js script references, deduplicate them, and do not expand scope to third-party hosts unless this task already authorizes them.",
        "Download up to max_scripts assets into a javascript/ directory under this intent's work directory. Do not execute JavaScript. If the limit is reached, include every skipped URL as an unexamined item.",
        "Run a simple regex over the downloaded files to find API-like routes, for example: (/api/[A-Za-z0-9_./?=&{}-]+|https?://[^\"'[:space:]]+). Deduplicate endpoints and preserve the source file for each match.",
        "Write script-manifest.json and api-endpoints.json matching their declared schemas. Include discovery counts and any unexamined scripts. Record a fact citing real tool output; do not claim full inventory when the artifact lists gaps.",
      ].join("\n"),
      capabilities: {
        tools: ["Bash", "Read", "Write"],
        required_tools: ["Bash", "Write"],
      },
      inputs: {
        site_url: "${{ inputs.site_url }}",
        analysis_depth: "${{ inputs.analysis_depth }}",
        max_scripts: "${{ inputs.max_scripts }}",
      },
      outputs: {
        script_manifest: {
          artifact: "script-manifest.json",
          schema: {
            type: "object",
            required: ["scripts", "unexamined"],
            properties: {
              scripts: {
                type: "array",
                items: {
                  type: "object",
                  required: ["url", "file", "sha256"],
                  properties: {
                    url: { type: "string" },
                    file: { type: "string" },
                    sha256: { type: "string" },
                  },
                },
              },
              unexamined: { type: "array", items: { type: "string" } },
            },
          },
        },
        api_endpoints: {
          artifact: "api-endpoints.json",
          schema: {
            type: "object",
            required: ["endpoints", "regex"],
            properties: {
              endpoints: {
                type: "array",
                items: {
                  type: "object",
                  required: ["url", "source_file"],
                  properties: {
                    url: { type: "string" },
                    source_file: { type: "string" },
                  },
                },
              },
              regex: { type: "string" },
            },
          },
        },
      },
    },
    {
      id: "review_endpoints",
      name: "Run non-destructive endpoint checks",
      required: true,
      depends_on: ["discover_and_extract"],
      instructions: [
        "Retrieve api_endpoints from discover_and_extract with read_workflow_output. Use bounded chunks for large manifests.",
        "Check only endpoints within this task's existing authorization and target scope. Use non-destructive GET requests; do not send state-changing methods, payloads that alter data, or credentials not provided to this task.",
        "Check for observable exposure, access-control differences, unsafe CORS, and reflected input using benign values. A route match alone is not a finding.",
        "Write security-review.json with each tested endpoint, check, result, evidence, and untested reason. Record verified facts and findings only when supported by real tool output.",
      ].join("\n"),
      capabilities: {
        tools: ["Bash", "Read", "Write"],
        required_tools: ["Bash", "Write"],
      },
      inputs: {
        site_url: "${{ inputs.site_url }}",
        endpoints: "${{ objectives.discover_and_extract.outputs.api_endpoints }}",
        script_manifest: "${{ objectives.discover_and_extract.outputs.script_manifest }}",
        analysis_depth: "${{ inputs.analysis_depth }}",
      },
      outputs: {
        review: {
          artifact: "security-review.json",
          schema: {
            type: "object",
            required: ["checked", "findings", "unexamined"],
            properties: {
              checked: {
                type: "array",
                items: {
                  type: "object",
                  required: ["endpoint", "check", "result"],
                  properties: {
                    endpoint: { type: "string" },
                    check: { type: "string" },
                    result: { type: "string" },
                    evidence: { type: "string" },
                  },
                },
              },
              findings: {
                type: "array",
                items: {
                  type: "object",
                  required: ["title", "severity", "evidence"],
                  properties: {
                    title: { type: "string" },
                    severity: {
                      type: "string",
                      enum: ["critical", "high", "medium", "low", "informational"],
                    },
                    evidence: { type: "string" },
                  },
                },
              },
              unexamined: { type: "array", items: { type: "string" } },
            },
          },
        },
      },
    },
    {
      id: "write_report",
      name: "Write the evidence-based report",
      required: true,
      depends_on: ["review_endpoints"],
      instructions: [
        "Retrieve security-review.json through read_workflow_output. Write report.md with scope, script and endpoint counts, checks performed, verified findings with evidence, unexamined items, and limitations.",
        "Separate confirmed observations from hypotheses. State explicitly that workflow completion does not mean full target coverage.",
        "Do not add new tests or access hosts outside the task's authorized scope.",
      ].join("\n"),
      capabilities: {
        tools: ["Read", "Write"],
        required_tools: ["Write"],
      },
      inputs: {
        site_url: "${{ inputs.site_url }}",
        review: "${{ objectives.review_endpoints.outputs.review }}",
      },
      outputs: { report: { artifact: "report.md" } },
    },
  ],
};
