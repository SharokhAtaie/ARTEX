"use client";

import * as React from "react";

import Link from "next/link";

import { toast } from "sonner";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Spinner } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { setVisibleInterval } from "@/lib/polling";
import type { TaskWorkflowStatus, WorkflowObjectiveState } from "@/lib/types";

function objectiveTone(status: string): string {
  switch (status) {
    case "satisfied":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "eligible":
      return "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-300";
    case "in_progress":
      return "border-cyan-500/30 bg-cyan-500/10 text-cyan-700 dark:text-cyan-300";
    case "blocked":
      return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    case "failed":
      return "border-destructive/30 bg-destructive/10 text-destructive";
    default:
      return "border-muted bg-muted text-muted-foreground";
  }
}

function ObjectiveCard({
  taskId,
  objective,
  onWaive,
}: {
  taskId: string;
  objective: WorkflowObjectiveState;
  onWaive: (objectiveID: string, reason: string) => Promise<void>;
}) {
  const canWaive = objective.required && !["satisfied", "not_applicable", "waived"].includes(objective.status);
  return (
    <Card>
      <CardHeader className="flex-row items-start justify-between gap-3 space-y-0">
        <div className="min-w-0">
          <CardTitle className="text-base">{objective.name || objective.id}</CardTitle>
          <p className="mt-1 text-xs text-muted-foreground">
            {objective.id} · {objective.required ? t("Mandatory") : t("Optional")}
          </p>
        </div>
        <Badge variant="outline" className={objectiveTone(objective.status)}>
          {t(objective.status)}
        </Badge>
      </CardHeader>
      <CardContent className="grid gap-3 text-sm">
        {objective.blocked_by && objective.blocked_by.length > 0 && (
          <p className="text-amber-700 dark:text-amber-300">
            {t("Blocked by: {items}", { items: objective.blocked_by.join(", ") })}
          </p>
        )}
        {objective.missing && objective.missing.length > 0 && (
          <div>
            <p className="mb-1 font-medium">{t("Outstanding requirements")}</p>
            <ul className="list-disc space-y-1 pl-5 text-muted-foreground">
              {objective.missing.map((item) => (
                <li key={item}>{item}</li>
              ))}
            </ul>
          </div>
        )}
        {objective.waiver && (
          <div className="rounded-md border border-amber-500/30 bg-amber-500/10 p-2 text-xs">
            {t("Waived by {actor}: {reason}", { actor: objective.waiver.actor, reason: objective.waiver.reason })}
          </div>
        )}
        {canWaive && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="w-fit"
            onClick={async () => {
              const reason = window.prompt(t("Explain why this mandatory objective is being waived"));
              if (!reason?.trim()) return;
              await onWaive(objective.id, reason.trim());
            }}
          >
            {t("Waive requirement")}
          </Button>
        )}
        {objective.intent_ids && objective.intent_ids.length > 0 && (
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
            <span className="text-muted-foreground">{t("Associated intents")}</span>
            {objective.intent_ids.map((intent) => (
              <Link
                key={intent}
                href={`/function/tasks/detail?id=${encodeURIComponent(taskId)}&tab=sessions`}
                className="font-medium text-primary underline-offset-4 hover:underline"
              >
                #{intent}
              </Link>
            ))}
          </div>
        )}
        {objective.tool_executions && objective.tool_executions.length > 0 && (
          <div>
            <p className="mb-1 font-medium">{t("Recorded tool executions")}</p>
            <ul className="space-y-1 text-xs text-muted-foreground">
              {objective.tool_executions.map((item) => (
                <li key={item.record_id}>
                  {item.name} · {item.success ? t("succeeded") : t("failed")}
                </li>
              ))}
            </ul>
          </div>
        )}
        {objective.artifacts && objective.artifacts.length > 0 && (
          <div>
            <p className="mb-1 font-medium">{t("Artifacts")}</p>
            <ul className="space-y-1 text-xs text-muted-foreground">
              {objective.artifacts.map((item) => {
                let result = t("missing");
                if (item.exists) {
                  if (!item.produced) result = t("present without worker receipt");
                  else result = item.valid ? t("validated") : t("invalid");
                }
                return (
                  <li key={item.name}>
                    {item.name} · {result}
                    {item.path ? ` · ${item.path}` : ""}
                    {item.message ? ` · ${item.message}` : ""}
                  </li>
                );
              })}
            </ul>
          </div>
        )}
        {objective.evidence && objective.evidence.length > 0 && (
          <div>
            <p className="mb-1 font-medium">{t("Evidence facts")}</p>
            <ul className="list-disc space-y-1 pl-5 text-xs text-muted-foreground">
              {objective.evidence.map((item) => (
                <li key={item.id}>
                  #{item.id} · {item.source} · {item.verified ? t("verified") : t("unverified")} · {item.summary}
                </li>
              ))}
            </ul>
          </div>
        )}
        {objective.coverage_records && objective.coverage_records.length > 0 && (
          <div>
            <p className="mb-1 font-medium">{t("Recorded coverage ledger entries")}</p>
            <ul className="space-y-1 text-xs text-muted-foreground">
              {objective.coverage_records.map((item) => (
                <li key={item.record_id}>
                  {item.surface} · {item.risk_area} · {item.outcome}
                </li>
              ))}
            </ul>
          </div>
        )}
        {objective.status === "not_applicable" && (
          <p className="text-muted-foreground">{t("The workflow condition evaluated false for this task's inputs.")}</p>
        )}
      </CardContent>
    </Card>
  );
}

export function WorkflowTab({ taskId }: { taskId: string }) {
  const [status, setStatus] = React.useState<TaskWorkflowStatus | null>(null);
  const [error, setError] = React.useState("");
  const [loading, setLoading] = React.useState(true);

  const load = React.useCallback(async () => {
    try {
      const next = await api.taskWorkflow(taskId);
      setStatus(next);
      setError(next.error ?? "");
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setLoading(false);
    }
  }, [taskId]);

  const waive = React.useCallback(
    async (objectiveID: string, reason: string) => {
      try {
        await api.waiveWorkflowObjective(taskId, objectiveID, reason);
        toast.success(t("Workflow requirement waived and recorded in task history"));
        await load();
      } catch (reasonError) {
        toast.error(t("Waiver failed: {error}", { error: (reasonError as Error).message }));
      }
    },
    [load, taskId],
  );

  React.useEffect(() => {
    void load();
    return setVisibleInterval(() => load(), 5000);
  }, [load]);

  if (loading)
    return (
      <div className="grid min-h-48 place-items-center">
        <Spinner />
      </div>
    );
  if (error || !status?.available)
    return (
      <Alert variant="destructive">
        <AlertTitle>{t("Workflow status unavailable")}</AlertTitle>
        <AlertDescription>
          {error || status?.error || t("The task's workflow snapshot could not be loaded.")}
        </AlertDescription>
      </Alert>
    );
  const state = status.state;
  if (!state)
    return (
      <Alert>
        <AlertTitle>{t("Workflow state unavailable")}</AlertTitle>
        <AlertDescription>{t("No derived objective state was returned.")}</AlertDescription>
      </Alert>
    );
  const hasWaivers = state.objectives.some((objective) => objective.status === "waived");
  let satisfactionLabel = t("Workflow incomplete");
  if (state.satisfied && hasWaivers) satisfactionLabel = t("Satisfied with waivers");
  else if (state.satisfied) satisfactionLabel = t("Workflow satisfied");

  return (
    <div className="grid gap-4">
      <Card>
        <CardHeader className="flex-row items-start justify-between gap-3 space-y-0">
          <div>
            <CardTitle>{status.name}</CardTitle>
            <p className="mt-1 text-xs text-muted-foreground">
              {state.workflow_id} · v{status.version} · {t("{mode} policy", { mode: status.mode ?? state.mode })}
            </p>
          </div>
          <Badge variant="outline" className={state.satisfied ? objectiveTone("satisfied") : objectiveTone("blocked")}>
            {satisfactionLabel}
          </Badge>
        </CardHeader>
        <CardContent className="text-sm text-muted-foreground">
          {t(
            "Workflow status reflects methodology requirements and evidence checks. It is not target coverage and does not mean the security investigation is complete.",
          )}
        </CardContent>
      </Card>
      <div className="grid gap-3 xl:grid-cols-2">
        {state.objectives.map((objective) => (
          <ObjectiveCard key={objective.id} taskId={taskId} objective={objective} onWaive={waive} />
        ))}
      </div>
      <p className="text-xs text-muted-foreground">
        {t(
          "For target coverage, review the Asset coverage tab. Use Sessions and the exploration graph to inspect tool results, facts, artifacts, and evidence.",
        )}
      </p>
    </div>
  );
}
