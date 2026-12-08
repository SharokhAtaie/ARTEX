"use client";

import * as React from "react";

import Link from "next/link";

import { Copy, Download, FileUp, Plus, Save, Trash2, Workflow as WorkflowIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type {
  WorkflowCapabilitySummary,
  WorkflowDefinition,
  WorkflowObjective,
  WorkflowPredicate,
  WorkflowRecord,
  WorkflowValidationError,
} from "@/lib/types";
import { jsReviewWorkflowExample } from "@/lib/workflow-examples";

const emptyDefinition = (): WorkflowDefinition => ({
  api_version: "artex/workflow/v1",
  schema_version: 1,
  id: "new-workflow",
  name: "New workflow",
  description: "",
  goal: "",
  version: "1.0.0",
  tags: [],
  enabled: false,
  policy: { mode: "adaptive", allow_additional_intents: true },
  resources: { max_intents: 100, max_artifact_bytes: 8388608 },
  objectives: [{ id: "objective-1", name: "First objective", required: true }],
});

function parseList(value: string): string[] {
  return value
    .split(",")
    .map((part) => part.trim())
    .filter(Boolean);
}

function listText(value?: string[]): string {
  return value?.join(", ") ?? "";
}

function stringifyDefinition(definition: WorkflowDefinition): string {
  return JSON.stringify(definition, null, 2);
}

function errorText(errors: WorkflowValidationError[]): string {
  return errors
    .map((item) => `${item.objective_id ? `objectives.${item.objective_id}.` : ""}${item.field}: ${item.message}`)
    .join("\n");
}

function selectedValues(event: React.ChangeEvent<HTMLSelectElement>): string[] {
  return Array.from(event.target.selectedOptions).map((option) => option.value);
}

function ObjectField({
  label,
  value,
  onChange,
  rows = 4,
}: {
  label: string;
  value: unknown;
  onChange: (value: Record<string, unknown> | undefined) => void;
  rows?: number;
}) {
  const [text, setText] = React.useState(value ? JSON.stringify(value, null, 2) : "");
  React.useEffect(() => setText(value ? JSON.stringify(value, null, 2) : ""), [value]);
  return (
    <div className="grid gap-1.5 text-sm">
      <span className="font-medium">{label}</span>
      <Textarea
        aria-label={label}
        rows={rows}
        value={text}
        className="font-mono text-xs"
        onChange={(event) => setText(event.target.value)}
        onBlur={() => {
          if (!text.trim()) {
            onChange(undefined);
            return;
          }
          try {
            const parsed: unknown = JSON.parse(text);
            if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed))
              throw new Error(t("Enter a JSON object"));
            onChange(parsed as Record<string, unknown>);
          } catch (error) {
            toast.error(t("Invalid JSON: {error}", { error: (error as Error).message }));
          }
        }}
      />
    </div>
  );
}

function ObjectiveEditor({
  objective,
  index,
  count,
  capabilities,
  onChange,
  onRemove,
}: {
  objective: WorkflowObjective;
  index: number;
  count: number;
  capabilities: WorkflowCapabilitySummary | null;
  onChange: (next: WorkflowObjective) => void;
  onRemove: () => void;
}) {
  const caps = objective.capabilities ?? {};
  const mcpTools = (capabilities?.mcp ?? []).flatMap((server) =>
    (server.tools ?? []).map((tool) => `mcp__${server.name}__${tool}`),
  );
  const allTools = [...new Set([...(capabilities?.tools ?? []).map((tool) => tool.key), ...mcpTools])].sort();
  const allSkills = (capabilities?.skills ?? []).map((skill) => skill.name).sort();
  const allAgents = (capabilities?.agents ?? []).map((agent) => agent.key).sort();
  const allMCP = (capabilities?.mcp ?? []).map((server) => server.name).sort();
  const approval = objective.approval ?? { required: false, question: "", decision: "approved as requested" };
  const updateCaps = (patch: Partial<NonNullable<WorkflowObjective["capabilities"]>>) =>
    onChange({ ...objective, capabilities: { ...caps, ...patch } });
  return (
    <section className="grid gap-3 rounded-lg border p-4">
      <div className="flex items-center justify-between gap-3">
        <h3 className="font-semibold">{t("Objective {index}", { index: index + 1 })}</h3>
        <Button type="button" variant="ghost" size="sm" disabled={count <= 1} onClick={onRemove}>
          <Trash2 className="size-4" /> {t("Remove")}
        </Button>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Objective ID")}</span>
          <Input
            aria-label={t("Objective ID")}
            value={objective.id}
            onChange={(event) => onChange({ ...objective, id: event.target.value })}
          />
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Name")}</span>
          <Input
            aria-label={t("Name")}
            value={objective.name}
            onChange={(event) => onChange({ ...objective, name: event.target.value })}
          />
        </div>
      </div>
      <div className="grid gap-1.5 text-sm">
        <span className="font-medium">{t("Description")}</span>
        <Input
          aria-label={t("Description")}
          value={objective.description ?? ""}
          onChange={(event) => onChange({ ...objective, description: event.target.value })}
        />
      </div>
      <div className="grid gap-1.5 text-sm">
        <span className="font-medium">{t("Instructions")}</span>
        <Textarea
          aria-label={t("Instructions")}
          rows={3}
          value={objective.instructions ?? ""}
          onChange={(event) => onChange({ ...objective, instructions: event.target.value })}
        />
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Depends on (comma-separated objective IDs)")}</span>
          <Input
            aria-label={t("Depends on (comma-separated objective IDs)")}
            value={listText(objective.depends_on)}
            onChange={(event) => onChange({ ...objective, depends_on: parseList(event.target.value) })}
          />
        </div>
        <div className="flex items-center gap-2 self-end pb-2 text-sm">
          <Checkbox
            aria-label={t("Mandatory objective")}
            checked={objective.required !== false}
            onCheckedChange={(checked) => onChange({ ...objective, required: checked === true })}
          />
          {t("Mandatory objective")}
          <span>{t("Mandatory objective")}</span>
        </div>
      </div>
      <div className="grid gap-3 md:grid-cols-2">
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Available tools")}</span>
          <select
            aria-label={t("Available tools")}
            multiple
            value={caps.tools ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ tools: selectedValues(event) })}
          >
            {allTools.map((tool) => (
              <option key={tool} value={tool}>
                {tool}
              </option>
            ))}
          </select>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Required tool executions")}</span>
          <select
            aria-label={t("Required tool executions")}
            multiple
            value={caps.required_tools ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ required_tools: selectedValues(event) })}
          >
            {allTools.map((tool) => (
              <option key={tool} value={tool}>
                {tool}
              </option>
            ))}
          </select>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Available skills")}</span>
          <select
            aria-label={t("Available skills")}
            multiple
            value={caps.skills ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ skills: selectedValues(event) })}
          >
            {allSkills.map((skill) => (
              <option key={skill} value={skill}>
                {skill}
              </option>
            ))}
          </select>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Required skill use")}</span>
          <select
            aria-label={t("Required skill use")}
            multiple
            value={caps.required_skills ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ required_skills: selectedValues(event) })}
          >
            {allSkills.map((skill) => (
              <option key={skill} value={skill}>
                {skill}
              </option>
            ))}
          </select>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Agent preferences")}</span>
          <select
            aria-label={t("Agent preferences")}
            multiple
            value={caps.agents ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ agents: selectedValues(event) })}
          >
            {allAgents.map((agent) => (
              <option key={agent} value={agent}>
                {agent}
              </option>
            ))}
          </select>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("MCP servers")}</span>
          <select
            aria-label={t("MCP servers")}
            multiple
            value={caps.mcp_servers ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ mcp_servers: selectedValues(event) })}
          >
            {allMCP.map((server) => (
              <option key={server} value={server}>
                {server}
              </option>
            ))}
          </select>
        </div>
        <div className="grid gap-1.5 text-sm md:col-span-2">
          <span className="font-medium">{t("MCP tools")}</span>
          <select
            aria-label={t("MCP tools")}
            multiple
            value={caps.mcp_tools ?? []}
            className="min-h-24 rounded-md border bg-background p-2 text-xs"
            onChange={(event) => updateCaps({ mcp_tools: selectedValues(event) })}
          >
            {mcpTools.map((tool) => (
              <option key={tool} value={tool}>
                {tool}
              </option>
            ))}
          </select>
        </div>
      </div>
      <ObjectField
        label={t("Objective input mappings")}
        value={objective.inputs}
        onChange={(inputs) => onChange({ ...objective, inputs: inputs as Record<string, string> | undefined })}
      />
      <ObjectField
        label={t("Expected outputs and artifact schemas")}
        value={objective.outputs}
        onChange={(outputs) => onChange({ ...objective, outputs: outputs as WorkflowObjective["outputs"] })}
      />
      <div className="grid gap-2">
        {objective.when ? (
          <ObjectField
            label={t("Applicability condition")}
            value={objective.when}
            onChange={(when) => onChange({ ...objective, when: when as WorkflowPredicate | undefined })}
            rows={5}
          />
        ) : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="w-fit"
            onClick={() =>
              onChange({
                ...objective,
                when: { type: "value_equals", reference: `\${{ inputs.enabled }}`, value: true },
              })
            }
          >
            {t("Add applicability condition")}
          </Button>
        )}
        {objective.completion ? (
          <ObjectField
            label={t("Completion predicate")}
            value={objective.completion}
            onChange={(completion) =>
              onChange({ ...objective, completion: completion as WorkflowPredicate | undefined })
            }
            rows={5}
          />
        ) : (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="w-fit"
            onClick={() => onChange({ ...objective, completion: { type: "fact_exists", source: "tool_output" } })}
          >
            {t("Add completion predicate")}
          </Button>
        )}
      </div>
      <div className="grid gap-3 rounded-md bg-muted/40 p-3 sm:grid-cols-2">
        <div className="flex items-center gap-2 text-sm">
          <Checkbox
            aria-label={t("Require operator approval")}
            checked={approval.required}
            onCheckedChange={(checked) =>
              onChange({
                ...objective,
                approval: {
                  required: checked === true,
                  question: approval.question,
                  decision: approval.decision,
                },
              })
            }
          />
          <span>{t("Require operator approval")}</span>
        </div>
        <div className="grid gap-1.5 text-sm">
          <span className="font-medium">{t("Approval decision text")}</span>
          <Input
            aria-label={t("Approval decision text")}
            value={approval.decision ?? "approved as requested"}
            onChange={(event) =>
              onChange({
                ...objective,
                approval: {
                  required: approval.required,
                  question: approval.question,
                  decision: event.target.value,
                },
              })
            }
          />
        </div>
        {objective.approval?.required && (
          <div className="grid gap-1.5 text-sm sm:col-span-2">
            <span className="font-medium">{t("Operator question")}</span>
            <Textarea
              aria-label={t("Operator question")}
              rows={2}
              value={objective.approval.question}
              onChange={(event) => onChange({ ...objective, approval: { ...approval, question: event.target.value } })}
            />
          </div>
        )}
        <div className="grid gap-1.5 text-sm sm:col-span-2">
          <span className="font-medium">{t("Failure behavior")}</span>
          <select
            aria-label={t("Failure behavior")}
            className="h-9 rounded-md border bg-background px-2"
            value={objective.failure ?? "block"}
            onChange={(event) =>
              onChange({ ...objective, failure: event.target.value as WorkflowObjective["failure"] })
            }
          >
            <option value="block">{t("Block dependent objectives")}</option>
            <option value="continue">{t("Continue planning alternatives")}</option>
            <option value="stop">{t("Stop this objective")}</option>
          </select>
        </div>
      </div>
    </section>
  );
}

export default function WorkflowsPage() {
  const [items, setItems] = React.useState<WorkflowRecord[]>([]);
  const [capabilities, setCapabilities] = React.useState<WorkflowCapabilitySummary | null>(null);
  const [selectedID, setSelectedID] = React.useState<number | null>(null);
  const [record, setRecord] = React.useState<WorkflowRecord | null>(null);
  const [draft, setDraft] = React.useState<WorkflowDefinition | null>(null);
  const [raw, setRaw] = React.useState("");
  const [rawMode, setRawMode] = React.useState<"json" | "yaml">("json");
  const [validationErrors, setValidationErrors] = React.useState<WorkflowValidationError[]>([]);
  const [search, setSearch] = React.useState("");
  const [filter, setFilter] = React.useState<"all" | "enabled" | "drafts">("all");
  const [tasks, setTasks] = React.useState<string[]>([]);
  const [busy, setBusy] = React.useState(false);
  const fileRef = React.useRef<HTMLInputElement>(null);

  const refresh = React.useCallback(async () => {
    const [workflows, registry] = await Promise.all([api.workflows(), api.workflowCapabilities()]);
    setItems(workflows);
    setCapabilities(registry);
  }, []);

  React.useEffect(() => {
    void refresh().catch((error) =>
      toast.error(t("Failed to load Workflows: {error}", { error: (error as Error).message })),
    );
  }, [refresh]);

  React.useEffect(() => {
    if (!selectedID) {
      setTasks([]);
      return;
    }
    api
      .workflowTasks(selectedID)
      .then(setTasks)
      .catch(() => setTasks([]));
  }, [selectedID]);

  const visible = React.useMemo(
    () =>
      items.filter((item) => {
        if (filter === "enabled" && !item.definition.enabled) return false;
        if (filter === "drafts" && item.definition.enabled) return false;
        const q = search.trim().toLowerCase();
        return (
          !q ||
          `${item.name} ${item.workflow_id} ${item.description} ${item.definition.tags?.join(" ") ?? ""}`
            .toLowerCase()
            .includes(q)
        );
      }),
    [items, filter, search],
  );

  const setDefinition = (next: WorkflowDefinition) => {
    setDraft(next);
    setRaw(stringifyDefinition(next));
    setRawMode("json");
    setValidationErrors([]);
  };

  const startNew = () => {
    setSelectedID(null);
    setRecord(null);
    setTasks([]);
    setRawMode("json");
    setDefinition(emptyDefinition());
  };

  const startJSReviewExample = () => {
    setSelectedID(null);
    setRecord(null);
    setTasks([]);
    setRawMode("json");
    setDefinition(structuredClone(jsReviewWorkflowExample));
  };

  const selectRecord = (item: WorkflowRecord) => {
    setSelectedID(item.id);
    setRecord(item);
    setRawMode("json");
    setDefinition(item.definition);
  };

  const updateDefinition = (patch: Partial<WorkflowDefinition>) => {
    if (draft) setDefinition({ ...draft, ...patch });
  };

  const updateObjective = (index: number, next: WorkflowObjective) => {
    if (!draft) return;
    const objectives = draft.objectives.map((objective, i) => (i === index ? next : objective));
    setDefinition({ ...draft, objectives });
  };

  const validate = async (source = raw) => {
    setBusy(true);
    try {
      const result = await api.validateWorkflow(source);
      setValidationErrors(result.errors ?? []);
      if (result.valid) {
        setDraft(result.definition);
        setRaw(stringifyDefinition(result.definition));
        setRawMode("json");
      }
      return result.valid;
    } catch (error) {
      setValidationErrors([{ field: "definition", message: (error as Error).message }]);
      return false;
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    if (!draft) return;
    setBusy(true);
    try {
      const validation = await api.validateWorkflow(raw);
      setValidationErrors(validation.errors ?? []);
      if (!validation.valid) return;
      const definition = validation.definition;
      setDraft(definition);
      setRaw(stringifyDefinition(definition));
      setRawMode("json");
      const saved = record ? await api.updateWorkflow(record.id, definition) : await api.createWorkflow(definition);
      setRecord(saved);
      setSelectedID(saved.id);
      setDefinition(saved.definition);
      await refresh();
      toast.success(t("Workflow saved"));
    } catch (error) {
      toast.error(t("Save failed: {error}", { error: (error as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  const importFile = async (file?: File) => {
    if (!file) return;
    const source = await file.text();
    setRecord(null);
    setSelectedID(null);
    setRaw(source);
    setRawMode(file.name.toLowerCase().endsWith(".json") ? "json" : "yaml");
    await validate(source);
  };

  const importAndSave = async () => {
    if (!raw.trim()) return;
    setBusy(true);
    try {
      const imported = await api.importWorkflow(raw);
      setRecord(imported);
      setSelectedID(imported.id);
      setDefinition(imported.definition);
      await refresh();
      toast.success(t("Workflow imported"));
    } catch (error) {
      toast.error(t("Import failed: {error}", { error: (error as Error).message }));
      await validate(raw);
    } finally {
      setBusy(false);
    }
  };

  const clone = async () => {
    if (!record) return;
    const id = window.prompt(t("New workflow ID"), `${record.workflow_id}-copy`);
    if (!id) return;
    const name = window.prompt(t("New workflow name"), `${record.name} copy`);
    if (!name) return;
    setBusy(true);
    try {
      const cloned = await api.cloneWorkflow(record.id, { id: id.trim(), name: name.trim() });
      await refresh();
      selectRecord(cloned);
      toast.success(t("Workflow cloned as a disabled draft"));
    } catch (error) {
      toast.error(t("Clone failed: {error}", { error: (error as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    if (!record || !window.confirm(t('Delete workflow "{name}"?', { name: record.name }))) return;
    setBusy(true);
    try {
      await api.deleteWorkflow(record.id);
      await refresh();
      startNew();
      toast.success(t("Workflow deleted; attached tasks retain their snapshots"));
    } catch (error) {
      toast.error(t("Delete failed: {error}", { error: (error as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  const download = async (format: "yaml" | "json") => {
    try {
      const content = record ? await api.workflowExport(record.id, format) : await api.workflowExportDraft(raw, format);
      const blob = new Blob([content], { type: format === "yaml" ? "application/yaml" : "application/json" });
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = `${record?.workflow_id ?? draft?.id ?? "workflow"}.workflow.${format}`;
      anchor.click();
      URL.revokeObjectURL(url);
    } catch (error) {
      toast.error(t("Export failed: {error}", { error: (error as Error).message }));
    }
  };

  const addObjective = () => {
    if (!draft) return;
    const id = `objective-${draft.objectives.length + 1}`;
    setDefinition({ ...draft, objectives: [...draft.objectives, { id, name: t("New objective"), required: true }] });
  };

  const switchEditor = async (mode: "json" | "yaml") => {
    if (mode === rawMode) return;
    setBusy(true);
    try {
      if (mode === "yaml") {
        setRaw(await api.workflowExportDraft(raw, "yaml"));
        setRawMode("yaml");
        return;
      }
      const result = await api.validateWorkflow(raw);
      setValidationErrors(result.errors ?? []);
      if (result.valid) {
        setDraft(result.definition);
        setRaw(stringifyDefinition(result.definition));
        setRawMode("json");
      }
    } catch (error) {
      toast.error(t("Editor conversion failed: {error}", { error: (error as Error).message }));
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="mx-auto flex h-full max-w-[1600px] min-h-0 flex-col gap-4 p-4 lg:p-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-semibold">
            <WorkflowIcon className="size-6" />
            {t("Workflows")}
          </h1>
          <p className="mt-1 text-sm text-muted-foreground">
            {t(
              "Reusable methodologies constrain the existing planner and workers. A satisfied workflow is not a security coverage percentage.",
            )}
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <input
            ref={fileRef}
            type="file"
            accept=".yaml,.yml,.json,application/json,application/yaml"
            className="hidden"
            onChange={(event) => void importFile(event.target.files?.[0])}
          />
          <Button variant="outline" onClick={() => fileRef.current?.click()}>
            <FileUp className="size-4" />
            {t("Import")}
          </Button>
          <Button variant="outline" onClick={startJSReviewExample}>
            <WorkflowIcon className="size-4" />
            {t("JS review example")}
          </Button>
          <Button onClick={startNew}>
            <Plus className="size-4" />
            {t("New workflow")}
          </Button>
        </div>
      </header>

      <div className="grid min-h-0 flex-1 gap-4 lg:grid-cols-[280px_minmax(0,1fr)]">
        <aside className="flex min-h-0 flex-col gap-3 rounded-lg border p-3">
          <Input
            placeholder={t("Search workflows")}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
          />
          <select
            className="h-9 rounded-md border bg-background px-2 text-sm"
            value={filter}
            onChange={(event) => setFilter(event.target.value as typeof filter)}
          >
            <option value="all">{t("All workflows")}</option>
            <option value="enabled">{t("Enabled")}</option>
            <option value="drafts">{t("Drafts")}</option>
          </select>
          <div className="min-h-0 flex-1 space-y-1 overflow-y-auto">
            {visible.map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => selectRecord(item)}
                className={`w-full rounded-md p-2 text-left hover:bg-muted ${selectedID === item.id ? "bg-muted" : ""}`}
              >
                <span className="block truncate text-sm font-medium">{item.name}</span>
                <span className="block truncate text-xs text-muted-foreground">
                  {item.workflow_id} · v{item.definition.version} ·{" "}
                  {item.definition.enabled ? t("Enabled") : t("Draft")}
                </span>
              </button>
            ))}
            {visible.length === 0 && (
              <p className="p-3 text-center text-sm text-muted-foreground">{t("No workflows found")}</p>
            )}
          </div>
        </aside>

        <section className="min-h-0 overflow-y-auto rounded-lg border p-4 lg:p-6">
          {!draft ? (
            <div className="grid h-full place-items-center text-sm text-muted-foreground">
              {t("Select a workflow or create a new one")}
            </div>
          ) : (
            <div className="mx-auto grid max-w-5xl gap-5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-lg font-semibold">{record ? t("Edit workflow") : t("Workflow draft")}</h2>
                <div className="flex flex-wrap gap-2">
                  {record && (
                    <Button variant="outline" size="sm" onClick={() => void clone()} disabled={busy}>
                      <Copy className="size-4" />
                      {t("Clone")}
                    </Button>
                  )}
                  <Button variant="outline" size="sm" onClick={() => void download("json")} disabled={busy}>
                    <Download className="size-4" />
                    JSON
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => void download("yaml")} disabled={busy}>
                    <Download className="size-4" />
                    YAML
                  </Button>
                  {record && (
                    <Button variant="destructive" size="sm" onClick={() => void remove()} disabled={busy}>
                      <Trash2 className="size-4" />
                      {t("Delete")}
                    </Button>
                  )}
                  <Button size="sm" onClick={() => void save()} disabled={busy}>
                    <Save className="size-4" />
                    {t("Save")}
                  </Button>
                </div>
              </div>

              <div className="grid gap-3 rounded-lg border p-4 sm:grid-cols-2">
                <div className="grid gap-1.5 text-sm">
                  <span className="font-medium">{t("Workflow ID")}</span>
                  <Input
                    aria-label={t("Workflow ID")}
                    value={draft.id}
                    onChange={(event) => updateDefinition({ id: event.target.value })}
                  />
                </div>
                <div className="grid gap-1.5 text-sm">
                  <span className="font-medium">{t("Name")}</span>
                  <Input
                    aria-label={t("Name")}
                    value={draft.name}
                    onChange={(event) => updateDefinition({ name: event.target.value })}
                  />
                </div>
                <div className="grid gap-1.5 text-sm sm:col-span-2">
                  <span className="font-medium">{t("Description")}</span>
                  <Textarea
                    aria-label={t("Description")}
                    rows={2}
                    value={draft.description}
                    onChange={(event) => updateDefinition({ description: event.target.value })}
                  />
                </div>
                <div className="grid gap-1.5 text-sm sm:col-span-2">
                  <span className="font-medium">{t("Task goal")}</span>
                  <Input
                    aria-label={t("Task goal")}
                    value={draft.goal ?? ""}
                    onChange={(event) => updateDefinition({ goal: event.target.value })}
                  />
                </div>
                <div className="grid gap-1.5 text-sm">
                  <span className="font-medium">{t("Version")}</span>
                  <Input
                    aria-label={t("Version")}
                    value={draft.version}
                    onChange={(event) => updateDefinition({ version: event.target.value })}
                  />
                </div>
                <div className="grid gap-1.5 text-sm">
                  <span className="font-medium">{t("Policy")}</span>
                  <select
                    aria-label={t("Policy")}
                    className="h-9 rounded-md border bg-background px-2"
                    value={draft.policy.mode}
                    onChange={(event) =>
                      updateDefinition({
                        policy: {
                          ...draft.policy,
                          mode: event.target.value as "adaptive" | "strict",
                          allow_additional_intents: event.target.value === "adaptive",
                        },
                      })
                    }
                  >
                    <option value="adaptive">{t("Adaptive")}</option>
                    <option value="strict">{t("Strict")}</option>
                  </select>
                </div>
                <div className="flex items-center gap-2 text-sm">
                  <Checkbox
                    aria-label={t("Enabled")}
                    checked={draft.enabled}
                    onCheckedChange={(checked) => updateDefinition({ enabled: checked === true })}
                  />
                  <span>{t("Enabled")}</span>
                </div>
                <div className="grid gap-1.5 text-sm">
                  <span className="font-medium">{t("Tags")}</span>
                  <Input
                    aria-label={t("Tags")}
                    value={listText(draft.tags)}
                    onChange={(event) => updateDefinition({ tags: parseList(event.target.value) })}
                  />
                </div>
                <div className="grid gap-1.5 text-sm">
                  <span className="font-medium">{t("Maximum intents")}</span>
                  <Input
                    aria-label={t("Maximum intents")}
                    type="number"
                    min={1}
                    max={1000}
                    value={draft.resources?.max_intents ?? 100}
                    onChange={(event) =>
                      updateDefinition({
                        resources: { ...draft.resources, max_intents: Number(event.target.value) || 1 },
                      })
                    }
                  />
                </div>
              </div>

              <ObjectField
                label={t("Workflow input schema (JSON Schema subset)")}
                value={draft.inputs as unknown}
                onChange={(inputs) => updateDefinition({ inputs: inputs as WorkflowDefinition["inputs"] })}
                rows={8}
              />

              <div className="grid gap-3">
                <div className="flex items-center justify-between">
                  <h3 className="font-semibold">{t("Objectives")}</h3>
                  <Button type="button" variant="outline" size="sm" onClick={addObjective}>
                    <Plus className="size-4" />
                    {t("Add objective")}
                  </Button>
                </div>
                {draft.objectives.map((objective, index) => (
                  <ObjectiveEditor
                    key={objective.id}
                    objective={objective}
                    index={index}
                    count={draft.objectives.length}
                    capabilities={capabilities}
                    onChange={(next) => updateObjective(index, next)}
                    onRemove={() =>
                      setDefinition({ ...draft, objectives: draft.objectives.filter((_, i) => i !== index) })
                    }
                  />
                ))}
              </div>

              <div className="grid gap-3 rounded-lg border p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h3 className="font-semibold">{t("YAML / JSON definition")}</h3>
                  <div className="flex gap-2">
                    <Button
                      variant={rawMode === "json" ? "default" : "outline"}
                      size="sm"
                      onClick={() => void switchEditor("json")}
                    >
                      JSON
                    </Button>
                    <Button
                      variant={rawMode === "yaml" ? "default" : "outline"}
                      size="sm"
                      onClick={() => void switchEditor("yaml")}
                    >
                      YAML
                    </Button>
                  </div>
                </div>
                <Textarea
                  className="min-h-[360px] font-mono text-xs"
                  value={raw}
                  onChange={(event) => setRaw(event.target.value)}
                />
                <div className="flex justify-end">
                  <Button variant="outline" onClick={() => void validate(raw)} disabled={busy}>
                    {t("Validate")}
                  </Button>
                  {rawMode === "yaml" && !record && (
                    <Button variant="outline" className="ml-2" onClick={() => void importAndSave()} disabled={busy}>
                      {t("Import and save")}
                    </Button>
                  )}
                </div>
                {validationErrors.length > 0 && (
                  <pre className="whitespace-pre-wrap rounded-md bg-destructive/10 p-3 text-xs text-destructive">
                    {errorText(validationErrors)}
                  </pre>
                )}
              </div>

              {record && (
                <div className="rounded-lg border p-4">
                  <h3 className="mb-2 font-semibold">{t("Associated tasks")}</h3>
                  {tasks.length === 0 ? (
                    <p className="text-sm text-muted-foreground">{t("No tasks use this workflow yet")}</p>
                  ) : (
                    <ul className="space-y-1 text-sm">
                      {tasks.map((id) => (
                        <li key={id}>
                          <Link
                            className="text-primary underline-offset-4 hover:underline"
                            href={`/function/tasks/detail?id=${encodeURIComponent(id)}`}
                          >
                            {t("Task #{id}", { id })}
                          </Link>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              )}
              <p className="text-xs text-muted-foreground">
                {t(
                  "Workflow progress reports methodology requirements. It does not measure target coverage or imply complete security investigation.",
                )}
              </p>
            </div>
          )}
        </section>
      </div>
    </main>
  );
}
