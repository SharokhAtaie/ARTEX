package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/workflow"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

func workflowTestDefinition(mode string, requiredTool string) workflow.Definition {
	objective := workflow.Objective{ID: "inventory", Name: "Inventory", Required: boolForWorkflowTest(true)}
	if requiredTool != "" {
		objective.Capabilities.RequiredTools = []string{requiredTool}
	}
	return workflow.Definition{
		APIVersion: workflow.APIVersion, Schema: 1, ID: "fixture", Name: "Workflow fixture",
		Description: "controlled workflow test", Version: "1.0.0", Enabled: true,
		Policy: workflow.Policy{Mode: mode}, Objectives: []workflow.Objective{objective},
	}
}

func boolForWorkflowTest(v bool) *bool { return &v }

func createWorkflowTask(t *testing.T, d *db.DB, def workflow.Definition) (*db.Task, workflow.TaskSnapshot) {
	t.Helper()
	if _, err := d.CreateWorkflowDefinition(def); err != nil {
		t.Fatal(err)
	}
	stored, err := d.GetWorkflowDefinitionByKey(def.ID)
	if err != nil || stored == nil {
		t.Fatalf("load workflow definition: %+v %v", stored, err)
	}
	t.Cleanup(func() { _, _ = d.DeleteWorkflowDefinition(stored.ID) })
	snapshot, err := workflow.NewTaskSnapshot(stored.Definition, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTaskWithOptions("workflow fixture task", "complete the workflow", db.TaskCreateOptions{
		WorkflowDefinitionID: stored.ID, WorkflowSnapshot: raw,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	return task, snapshot
}

func TestWorkflowIntentAdmissionUsesTrustedPrerequisiteStatePG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflowTestDefinition("strict", "")
	def.Objectives = append(def.Objectives, workflow.Objective{ID: "report", Name: "Report", Required: boolForWorkflowTest(true), DependsOn: []string{"inventory"}})
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	state, observed, err := collectWorkflowState(snapshot, store, task.ID, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := workflowIntentAdmission(snapshot, state, observed, "report"); got == nil || !strings.Contains(got.Error(), "blocked") {
		t.Fatalf("dependent objective admission error = %v, want blocked", got)
	}

	planner := NewToolSet(store, "planner")
	planner.SetWorkflowSnapshot(&snapshot)
	planner.SetWorkflowAdmission(func(id string) error {
		fresh, obs, err := collectWorkflowState(snapshot, store, task.ID, t.TempDir(), nil)
		if err != nil {
			return err
		}
		return workflowIntentAdmission(snapshot, fresh, obs, id)
	})
	missingAssociation := callGuardTool(t, planner.addIntent(), `{"summary":"unassociated extra exploration"}`)
	if !missingAssociation.IsError || !strings.Contains(missingAssociation.Flatten(), "strict workflow") {
		t.Fatalf("strict mode accepted unassociated intent: %q", missingAssociation.Flatten())
	}
	blocked := callGuardTool(t, planner.addIntent(), `{"summary":"write the report early","workflow_objective_id":"report"}`)
	if !blocked.IsError || !strings.Contains(blocked.Flatten(), "blocked") {
		t.Fatalf("planner bypassed the dependency gate: %q", blocked.Flatten())
	}

	accepted := callGuardTool(t, planner.addIntent(), `{"summary":"inventory the supplied fixture","workflow_objective_id":"inventory"}`)
	if accepted.IsError {
		t.Fatalf("eligible workflow intent was refused: %s", accepted.Flatten())
	}
	var intentID int64
	if _, err := fmt.Sscanf(accepted.Flatten(), "intent created: %d", &intentID); err != nil || intentID <= 0 {
		t.Fatalf("intent result %q: %v", accepted.Flatten(), err)
	}
	node, err := store.GetNode(intentID)
	if err != nil || node == nil {
		t.Fatalf("load objective intent: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(node.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["workflow_id"] != def.ID || payload["workflow_version"] != def.Version || payload["workflow_objective_id"] != "inventory" {
		t.Fatalf("intent lost durable workflow association: %+v", payload)
	}
}

func TestWorkerRechecksWorkflowPrerequisitesBeforeExecutionPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflowTestDefinition("strict", "")
	def.Objectives = append(def.Objectives, workflow.Objective{ID: "report", Name: "Report", Required: boolForWorkflowTest(true), DependsOn: []string{"inventory"}})
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	intentID, err := store.AddIntent(map[string]any{
		"summary": "try to run the blocked report stage", "workflow_id": def.ID,
		"workflow_version": def.Version, "workflow_objective_id": "report",
	}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intent, err := store.GetNode(intentID)
	if err != nil || intent == nil {
		t.Fatalf("load blocked workflow intent: %+v %v", intent, err)
	}
	provider := &captureReqProvider{}
	worker := NewWorker(provider, "fixture", t.TempDir(), nil, 100000, 2)
	worker.SetWorkflowSnapshot(&snapshot)
	if _, _, err := worker.Execute(t.Context(), "work#1", task.ID, nil, store, intent, nil, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("worker executed a now-blocked workflow objective: %v", err)
	}
	provider.mu.Lock()
	calls := len(provider.reqs)
	provider.mu.Unlock()
	if calls != 0 {
		t.Fatalf("worker called the model before prerequisite revalidation (%d calls)", calls)
	}
}

func TestOptionalWorkflowObjectiveIsDispatchableButDoesNotBlockGoalMetPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflowTestDefinition("strict", "")
	def.Objectives = append(def.Objectives, workflow.Objective{ID: "extra", Name: "Optional follow-up", Required: boolForWorkflowTest(false)})
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	state, observed, err := collectWorkflowState(snapshot, store, task.ID, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if state.Satisfied || state.Objectives[1].Status != "eligible" {
		t.Fatalf("optional objective was not dispatchable: %+v", state)
	}
	if err := workflowIntentAdmission(snapshot, state, observed, "extra"); err != nil {
		t.Fatalf("strict workflow rejected its eligible optional objective: %v", err)
	}

	goals, err := store.ListByKind(db.KindGoal, 100)
	if err != nil || len(goals) != 2 {
		t.Fatalf("expected required and optional objective goals: %d %v", len(goals), err)
	}
	var requiredGoal, optionalGoal *db.Node
	for _, goal := range goals {
		var payload map[string]any
		if err := json.Unmarshal(goal.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["workflow_objective_id"] == "inventory" {
			requiredGoal = goal
		} else if payload["workflow_objective_id"] == "extra" {
			optionalGoal = goal
		}
	}
	if requiredGoal == nil || optionalGoal == nil || !workflow.IsOptionalGoalPayload(optionalGoal.Payload) {
		t.Fatalf("objective goal requirements were not retained: required=%+v optional=%+v", requiredGoal, optionalGoal)
	}
	if err := store.SetNodeState(requiredGoal.ID, "met"); err != nil {
		t.Fatal(err)
	}
	planner := NewToolSet(store, "planner")
	planner.SetTaskID(task.ID)
	planner.SetWorkflowSnapshot(&snapshot)
	planner.SetWorkflowGoalCheck(func(_ context.Context, objectiveID string) error {
		_, currentObserved, err := collectWorkflowState(snapshot, store, task.ID, t.TempDir(), nil)
		if err != nil {
			return err
		}
		return workflowGoalCheck(snapshot, objectiveID, currentObserved)
	})
	result := callGuardTool(t, planner.goalMet(), `{"reason":"all mandatory methodology requirements have verified evidence"}`)
	if result.IsError || !planner.GoalMet {
		t.Fatalf("an open optional objective blocked task completion: met=%v result=%q", planner.GoalMet, result.Flatten())
	}
}

func TestOptionalWorkflowIntentReservesCapacityForMandatoryObjectives(t *testing.T) {
	def := workflow.Definition{
		APIVersion: workflow.APIVersion, ID: "capacity", Name: "Capacity", Description: "fixture", Version: "1.0.0", Enabled: true,
		Policy: workflow.Policy{Mode: "adaptive"}, Resources: workflow.Resources{MaxIntents: 2},
		Objectives: []workflow.Objective{
			{ID: "required-a", Name: "Required A", Required: boolForWorkflowTest(true)},
			{ID: "required-b", Name: "Required B", Required: boolForWorkflowTest(true)},
			{ID: "extra", Name: "Optional extra", Required: boolForWorkflowTest(false)},
		},
	}
	snapshot := workflow.TaskSnapshot{Definition: def}
	observed := workflow.Observation{}
	state := workflow.Evaluate(snapshot, observed)
	if err := workflowIntentAdmission(snapshot, state, observed, "extra"); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("optional objective consumed mandatory capacity: %v", err)
	}
	if err := workflowIntentAdmission(snapshot, state, observed, "required-a"); err != nil {
		t.Fatalf("eligible mandatory objective could not use its reserved intent slot: %v", err)
	}
	observed.TotalIntents = 1
	observed.Intents = map[string][]workflow.IntentObservation{"required-a": {{ID: "1", State: "done"}}}
	state = workflow.Evaluate(snapshot, observed)
	if err := workflowIntentAdmission(snapshot, state, observed, "required-a"); err == nil || !strings.Contains(err.Error(), "other mandatory objectives") {
		t.Fatalf("additional intent consumed the other mandatory objective's slot: %v", err)
	}
	def.Objectives[1].DependsOn = []string{"required-a"}
	snapshot.Definition = def
	state = workflow.Evaluate(snapshot, observed)
	if state.Objectives[1].Status != "blocked" {
		t.Fatalf("dependent objective status = %q, want blocked", state.Objectives[1].Status)
	}
	if err := workflowIntentAdmission(snapshot, state, observed, "required-a"); err != nil {
		t.Fatalf("required predecessor could not use capacity to complete before its dependent: %v", err)
	}
}

func TestStrictWorkflowToolFilterKeepsOnlyObjectiveCapabilities(t *testing.T) {
	objective := workflow.Objective{Capabilities: workflow.Capabilities{
		Tools: []string{"Read", "mcp__api__scan"}, Skills: []string{"api-review"},
		MCPServers: []string{"recon"}, MCPTools: []string{"mcp__docs__fetch"},
	}}
	tools := []actool.CoreTool{
		actool.Build(actool.Spec{Name: "Bash"}),
		actool.Build(actool.Spec{Name: "Read"}),
		actool.Build(actool.Spec{Name: "record_fact"}),
		actool.Build(actool.Spec{Name: "Skill"}),
		actool.Build(actool.Spec{Name: "mcp__api__scan"}),
		actool.Build(actool.Spec{Name: "mcp__recon__enumerate"}),
		actool.Build(actool.Spec{Name: "mcp__docs__fetch"}),
		actool.Build(actool.Spec{Name: "mcp__other__execute"}),
	}
	filtered, deferred := filterStrictWorkflowTools(tools, DeferredInfo{
		Deferred:    []string{"mcp__api__scan", "mcp__recon__enumerate", "mcp__docs__fetch"},
		GlobalNames: []string{"mcp__api__scan", "mcp__other__execute"},
	}, objective)
	names := map[string]bool{}
	for _, tool := range filtered {
		names[tool.Name()] = true
	}
	for _, name := range []string{"Read", "record_fact", "Skill", "mcp__api__scan", "mcp__recon__enumerate", "mcp__docs__fetch"} {
		if !names[name] {
			t.Errorf("strict workflow hid permitted tool %q", name)
		}
	}
	for _, name := range []string{"Bash", "mcp__other__execute"} {
		if names[name] {
			t.Errorf("strict workflow exposed undeclared tool %q", name)
		}
	}
	if got := strings.Join(deferred.Deferred, ","); got != "mcp__api__scan,mcp__recon__enumerate,mcp__docs__fetch" {
		t.Fatalf("deferred tool scope = %q", got)
	}
	if got := strings.Join(deferred.GlobalNames, ","); got != "mcp__api__scan" {
		t.Fatalf("global MCP scope = %q", got)
	}
	if deferred.Unlock == nil || !deferred.Unlock.Has("mcp__api__scan") || deferred.Unlock.Has("mcp__other__execute") {
		t.Fatalf("strict workflow unlock scope = %+v", deferred.Unlock)
	}
	additional := workflowAdditionalCapabilityObjective(workflow.Definition{Objectives: []workflow.Objective{
		objective,
		{Capabilities: workflow.Capabilities{Tools: []string{"Bash"}, Skills: []string{"secondary-review"}}},
	}})
	if !strictWorkflowToolAllowed("Read", additional) || !strictWorkflowToolAllowed("Bash", additional) || strictWorkflowToolAllowed("WebFetch", additional) {
		t.Fatalf("strict additional-intent capability union is incorrect: %+v", additional.Capabilities)
	}
}

func TestExistingPlannerReceivesWorkflowStateAndWritesAssociatedIntentPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, snapshot := createWorkflowTask(t, d, workflowTestDefinition("strict", ""))
	store := d.Exploration(task.ExplorationID)
	sawWorkflowState := false
	strictPlannerScope := false
	provider := &progressProbeProvider{response: func(call int, request llm.CompletionRequest) (llm.Message, string, error) {
		if call == 1 {
			raw, _ := json.Marshal(request)
			sawWorkflowState = strings.Contains(string(raw), "Workflow: Workflow fixture") && strings.Contains(string(raw), "inventory [mandatory] eligible")
			strictPlannerScope = strings.Contains(string(raw), `"name":"add_intent"`) && !strings.Contains(string(raw), `"name":"Bash"`) && !strings.Contains(string(raw), `"name":"WebFetch"`) && !strings.Contains(string(raw), `"name":"Skill"`)
			return progressTool("add_intent", map[string]any{"summary": "inventory the supplied local fixture", "workflow_objective_id": "inventory"}), "tool_use", nil
		}
		return progressText("The inventory objective intent is queued."), "end_turn", nil
	}}
	planner := NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 4)
	planner.SetNonStreaming(func() bool { return true })
	planner.SetWorkflowSnapshot(&snapshot)
	met, _, err := planner.Plan(t.Context(), task.ID, nil, store, "Complete the attached workflow", nil, nil, nil)
	if err != nil || met || !sawWorkflowState || !strictPlannerScope {
		t.Fatalf("met=%v sawWorkflowState=%v strictPlannerScope=%v err=%v", met, sawWorkflowState, strictPlannerScope, err)
	}
	frontier, err := store.ReadyFrontier(10)
	if err != nil || len(frontier) != 1 {
		t.Fatalf("ready frontier=%+v err=%v", frontier, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(frontier[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["workflow_objective_id"] != "inventory" {
		t.Fatalf("planner intent lacks objective association: %+v", payload)
	}
}

func TestWorkflowMainAgentCannotGenerateIntentsDirectlyPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, snapshot := createWorkflowTask(t, d, workflowTestDefinition("strict", ""))
	store := d.Exploration(task.ExplorationID)
	sawWorkflowSummary, exposedAddIntent, exposedAddHint := false, false, false
	provider := &progressProbeProvider{response: func(_ int, request llm.CompletionRequest) (llm.Message, string, error) {
		raw, _ := json.Marshal(request)
		sawWorkflowSummary = strings.Contains(string(raw), "Workflow: Workflow fixture")
		exposedAddIntent = strings.Contains(string(raw), `"name":"add_intent"`)
		exposedAddHint = strings.Contains(string(raw), `"name":"add_hint"`)
		return progressText("I will pass this request to the task planner."), "end_turn", nil
	}}
	main := NewMainAgent(provider, "fixture", t.TempDir(), nil, 100000, 3)
	main.SetNonStreaming(func() bool { return true })
	main.SetWorkflowSnapshot(&snapshot)
	if _, err := main.Chat(t.Context(), task.ID, 0, nil, store, "Complete the attached workflow", "Please run an additional scan", nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !sawWorkflowSummary || exposedAddIntent || !exposedAddHint {
		t.Fatalf("workflow operator tool surface: summary=%v add_intent=%v add_hint=%v", sawWorkflowSummary, exposedAddIntent, exposedAddHint)
	}
}

func TestWorkflowProveGoalRequiresTrustedToolExecutionPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflowTestDefinition("adaptive", "required-scan")
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	goals, err := store.ListByKind(db.KindGoal, 100)
	if err != nil || len(goals) != 1 {
		t.Fatalf("workflow objective goals: %d %v", len(goals), err)
	}
	goalID := goals[0].ID

	intentID, err := store.AddIntent(map[string]any{
		"summary": "execute required scan", "workflow_id": def.ID,
		"workflow_version": def.Version, "workflow_objective_id": "inventory",
	}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	quote := "fixture scan completed with one result"
	appendToolResult := func(tool string, callID string) {
		t.Helper()
		if _, err := store.AppendActivity(db.Activity{NodeID: &intentID, Worker: "worker", Kind: "tool_use", Tool: tool, ToolUseID: callID, Summary: "run fixture"}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AppendActivity(db.Activity{NodeID: &intentID, Worker: "worker", Kind: "tool_result", Tool: tool, ToolUseID: callID, Summary: quote, Detail: quote}); err != nil {
			t.Fatal(err)
		}
	}
	appendToolResult("other-tool", "call-other")
	worker := NewToolSet(store, "worker")
	worker.SetOwnerNode(intentID)
	worker.SetTaskID(task.ID)
	makeFact := func() int64 {
		t.Helper()
		in := fmt.Sprintf(`{"summary":"%s","evidence":%q,"source":"tool_output","confidence":"observed","intent_id":%d}`, quote, quote, intentID)
		result := callGuardTool(t, worker.recordFact(), in)
		if result.IsError {
			t.Fatalf("record_fact: %s", result.Flatten())
		}
		id, err := strconv.ParseInt(strings.TrimPrefix(result.Flatten(), "fact recorded: "), 10, 64)
		if err != nil {
			t.Fatalf("fact id from %q: %v", result.Flatten(), err)
		}
		return id
	}
	firstFact := makeFact()
	planner := NewToolSet(store, "planner")
	planner.SetTaskID(task.ID)
	planner.SetWorkflowSnapshot(&snapshot)
	planner.SetWorkflowGoalCheck(func(_ context.Context, objectiveID string) error {
		observed, err := store.WorkflowObservations(task.ID, snapshot)
		if err != nil {
			return err
		}
		return workflowGoalCheck(snapshot, objectiveID, observed)
	})
	prove := func(factID int64) actool.Result {
		t.Helper()
		return callGuardTool(t, planner.proveGoal(), fmt.Sprintf(`{"goal_id":%d,"evidence_id":%d,"reason":"verified workflow evidence"}`, goalID, factID))
	}
	refused := prove(firstFact)
	if !refused.IsError || !strings.Contains(refused.Flatten(), "required tool execution: required-scan") {
		t.Fatalf("goal proof without required tool record was accepted: %q", refused.Flatten())
	}
	if nodeState(t, store, goalID) != "open" {
		t.Fatal("workflow goal closed without required tool execution")
	}

	appendToolResult("required-scan", "call-required")
	secondFact := makeFact()
	accepted := prove(secondFact)
	if accepted.IsError {
		t.Fatalf("goal proof with trusted tool and fact evidence was refused: %s", accepted.Flatten())
	}
	if nodeState(t, store, goalID) != "met" {
		t.Fatal("workflow goal did not close after requirements were satisfied")
	}
}

func TestWorkflowArtifactHandoffIsTaskAndObjectiveConfinedPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflow.Definition{APIVersion: workflow.APIVersion, Schema: 1, ID: "handoff", Name: "Artifact handoff", Description: "fixture", Version: "1.0.0", Enabled: true,
		Policy: workflow.Policy{Mode: "strict"},
		Objectives: []workflow.Objective{
			{ID: "inventory", Name: "Inventory", Required: boolForWorkflowTest(true), Outputs: map[string]workflow.Output{
				"manifest": {Artifact: "manifest.json", Schema: &workflow.ValueSchema{Type: "object", Required: []string{"files"}, Properties: map[string]workflow.ValueSchema{
					"files": {Type: "array", Items: &workflow.ValueSchema{Type: "object", Required: []string{"name"}, Properties: map[string]workflow.ValueSchema{"name": {Type: "string"}}}},
				}}},
			}},
			{ID: "review", Name: "Review", Required: boolForWorkflowTest(true), DependsOn: []string{"inventory"}, Inputs: map[string]string{"manifest": "${{ objectives.inventory.outputs.manifest.files }}"}},
		},
	}
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	addIntent := func(objectiveID string) int64 {
		t.Helper()
		id, err := store.AddIntent(map[string]any{"summary": "fixture " + objectiveID, "workflow_id": def.ID, "workflow_version": def.Version, "workflow_objective_id": objectiveID}, 5, nil, "planner")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	producerID := addIntent("inventory")
	addIntent("review")
	runDir := filepath.Join(t.TempDir(), "tasks", fmt.Sprint(task.ID), "i"+fmt.Sprint(producerID))
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	artifactBytes := []byte(`{"files":[{"name":"main.js"}]}`)
	artifactFile := filepath.Join(runDir, "manifest.json")
	if err := os.WriteFile(artifactFile, artifactBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	goals, err := store.ListByKind(db.KindGoal, 100)
	if err != nil || len(goals) != 2 {
		t.Fatalf("workflow goals=%d err=%v", len(goals), err)
	}
	for _, goal := range goals {
		var payload map[string]any
		_ = json.Unmarshal(goal.Payload, &payload)
		if payload["workflow_objective_id"] == "inventory" {
			if err := store.SetNodeState(goal.ID, "met"); err != nil {
				t.Fatal(err)
			}
		}
	}
	tools := NewToolSet(store, "worker")
	tools.SetTaskID(task.ID)
	tools.SetWorkBase(filepath.Dir(filepath.Dir(filepath.Dir(runDir))))
	tools.SetWorkflowSnapshot(&snapshot)
	tools.SetWorkflowObjectiveID("review")
	unreceipted := callGuardTool(t, tools.readWorkflowOutput(), `{"objective_id":"inventory","output":"manifest","json_pointer":"/files/0/name","max_bytes":100}`)
	if !unreceipted.IsError || !strings.Contains(unreceipted.Flatten(), "receipt") {
		t.Fatalf("unreceipted workspace file was accepted: %q", unreceipted.Flatten())
	}
	digest := sha256.Sum256(artifactBytes)
	receipt, err := json.Marshal(map[string]any{
		"workflow_id": def.ID, "workflow_version": def.Version, "objective_id": "inventory",
		"output": "manifest", "path": "manifest.json", "sha256": hex.EncodeToString(digest[:]), "size": len(artifactBytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendActivity(db.Activity{NodeID: &producerID, Worker: "planner", Kind: "workflow_artifact", Summary: "forged receipt", Metadata: receipt}); err != nil {
		t.Fatal(err)
	}
	forgedReceipt := callGuardTool(t, tools.readWorkflowOutput(), `{"objective_id":"inventory","output":"manifest"}`)
	if !forgedReceipt.IsError || !strings.Contains(forgedReceipt.Flatten(), "receipt") {
		t.Fatalf("planner-attributed artifact receipt was accepted: %q", forgedReceipt.Flatten())
	}
	if _, err := store.AppendActivity(db.Activity{NodeID: &producerID, Worker: "work#1", Kind: "workflow_artifact", Summary: "Workflow output produced by the worker", Detail: "manifest.json", Metadata: receipt}); err != nil {
		t.Fatal(err)
	}
	result := callGuardTool(t, tools.readWorkflowOutput(), `{"objective_id":"inventory","output":"manifest","json_pointer":"/files/0/name","max_bytes":100}`)
	if result.IsError || !strings.Contains(result.Flatten(), "main.js") {
		t.Fatalf("read workflow output: %v %q", result.IsError, result.Flatten())
	}
	wrongObjective := callGuardTool(t, tools.readWorkflowOutput(), `{"objective_id":"review","output":"manifest"}`)
	if !wrongObjective.IsError || !strings.Contains(wrongObjective.Flatten(), "dependency") {
		t.Fatalf("unrelated output read result: %v %q", wrongObjective.IsError, wrongObjective.Flatten())
	}
	missingOutput := callGuardTool(t, tools.readWorkflowOutput(), `{"objective_id":"inventory","output":"not-declared"}`)
	if !missingOutput.IsError || !strings.Contains(missingOutput.Flatten(), "not declared") {
		t.Fatalf("undeclared output read result: %v %q", missingOutput.IsError, missingOutput.Flatten())
	}
	if err := os.WriteFile(artifactFile, []byte(`{"files":[{"name":"changed.js"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := callGuardTool(t, tools.readWorkflowOutput(), `{"objective_id":"inventory","output":"manifest"}`)
	if !changed.IsError || !strings.Contains(changed.Flatten(), "receipt") {
		t.Fatalf("artifact mutation after receipt was accepted: %q", changed.Flatten())
	}
}

func TestExistingWorkerRecordsTrustedWorkflowArtifactReceiptPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflow.Definition{
		APIVersion: workflow.APIVersion, Schema: 1, ID: "worker-artifact", Name: "Worker artifact", Description: "fixture", Version: "1.0.0", Enabled: true,
		Policy: workflow.Policy{Mode: "strict"},
		Objectives: []workflow.Objective{{
			ID: "inventory", Name: "Inventory", Required: boolForWorkflowTest(true),
			Capabilities: workflow.Capabilities{Tools: []string{"Write"}},
			Outputs: map[string]workflow.Output{"manifest": {Artifact: "manifest.json", Schema: &workflow.ValueSchema{
				Type: "object", Required: []string{"files"}, Properties: map[string]workflow.ValueSchema{"files": {Type: "array", Items: &workflow.ValueSchema{Type: "string"}}},
			}}},
		}},
	}
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	intentID, err := store.AddIntent(map[string]any{
		"summary": "write the declared fixture manifest", "workflow_id": def.ID,
		"workflow_version": def.Version, "workflow_objective_id": "inventory",
	}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intent, err := store.GetNode(intentID)
	if err != nil || intent == nil {
		t.Fatalf("load workflow intent: %+v %v", intent, err)
	}
	workDir := t.TempDir()
	worker := NewWorker(toolCallThenStop("Write", `{"file_path":"manifest.json","content":"{\"files\":[\"main.js\"]}"}`), "fixture", workDir, nil, 0, 3)
	worker.SetWorkflowSnapshot(&snapshot)
	emit := func(activity db.Activity) {
		if _, err := store.AppendActivity(activity); err != nil {
			t.Errorf("append worker activity: %v", err)
		}
	}
	if _, _, err := worker.Execute(t.Context(), "work#1", task.ID, nil, store, intent, nil, emit, nil, nil); err != nil {
		t.Fatal(err)
	}
	state, observed, err := collectWorkflowState(snapshot, store, task.ID, workDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	artifact := observed.Artifacts["inventory"]["manifest"]
	if !artifact.Exists || !artifact.Produced || !artifact.Valid || state.Objectives[0].Status != "eligible" {
		t.Fatalf("existing worker output was not registered and validated: artifact=%+v objective=%+v", artifact, state.Objectives[0])
	}
	if receipt := observed.ArtifactReceipts["inventory"]["manifest"][strconv.FormatInt(intentID, 10)]; receipt.SHA256 == "" {
		t.Fatalf("trusted output receipt missing from existing activity ledger: %+v", observed.ArtifactReceipts)
	}
}

func TestWorkflowCoverageAndSkillEvidenceUseExistingLedgersPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflowTestDefinition("adaptive", "")
	def.Objectives[0].Capabilities.RequiredSkills = []string{"review-skill"}
	def.Objectives[0].Completion = &workflow.Predicate{Type: "coverage_record_exists", Surface: "/api", RiskArea: "xss"}
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	intentID, err := store.AddIntent(map[string]any{"summary": "review API", "workflow_id": def.ID, "workflow_version": def.Version, "workflow_objective_id": "inventory"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Assets().RecordCoverage(task.ID, db.CoverageEntry{Surface: "/api", RiskArea: "xss", Outcome: db.OutcomeNeedsFollowUp, Evidence: "one parameter remains open", Reason: "deferred to the next review", Worker: "worker", IntentID: intentID}); err != nil {
		t.Fatal(err)
	}
	state, observed, err := collectWorkflowState(snapshot, store, task.ID, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if state.Satisfied || len(state.Objectives[0].Missing) != 1 || !strings.Contains(state.Objectives[0].Missing[0], "required skill use") {
		t.Fatalf("coverage ledger alone satisfied a skill requirement: %+v", state.Objectives[0])
	}
	if err := d.InsertSkillUsage(&db.SkillUsage{Skill: "review-skill", AgentKey: "worker", TaskID: task.ID, ExplorationID: task.ExplorationID, IntentID: intentID, Found: true}); err != nil {
		t.Fatal(err)
	}
	state, observed, err = collectWorkflowState(snapshot, store, task.ID, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if state.Satisfied || state.Objectives[0].Status != "eligible" || len(state.Objectives[0].Missing) != 0 {
		t.Fatalf("trusted skill + coverage records should make the objective eligible, not complete: %+v", state.Objectives[0])
	}
	if !observed.Skills["inventory"]["review-skill"] || len(observed.Coverage["inventory"]) != 1 {
		t.Fatalf("existing ledgers not associated to objective: skills=%v coverage=%v", observed.Skills, observed.Coverage)
	}
}

func TestWorkflowApprovalRequiresARecordedOperatorDecisionPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	def := workflowTestDefinition("adaptive", "")
	decision := workflow.DefaultOperatorDecision
	def.Objectives[0].Approval = &workflow.Approval{Required: true, Question: "Approve the local review? Reply exactly as requested.", Decision: decision}
	task, snapshot := createWorkflowTask(t, d, def)
	store := d.Exploration(task.ExplorationID)
	intentID, err := store.AddIntent(map[string]any{"summary": "request workflow approval", "workflow_id": def.ID, "workflow_version": def.Version, "workflow_objective_id": "inventory"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	planner := NewToolSet(store, "planner")
	planner.SetWorkflowSnapshot(&snapshot)
	planner.SetWorkflowGoalCheck(func(_ context.Context, objectiveID string) error {
		observed, err := store.WorkflowObservations(task.ID, snapshot)
		if err != nil {
			return err
		}
		return workflowGoalCheck(snapshot, objectiveID, observed)
	})
	if _, err := store.AppendActivity(db.Activity{NodeID: &intentID, Worker: "worker", Kind: "tool_use", Tool: "ask_operator", ToolUseID: "approval-call", Summary: "request approval"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendActivity(db.Activity{NodeID: &intentID, Worker: "worker", Kind: "tool_result", Tool: "ask_operator", ToolUseID: "approval-call", Summary: "approval request opened", Detail: "approval request opened"}); err != nil {
		t.Fatal(err)
	}
	worker := NewToolSet(store, "worker")
	worker.SetOwnerNode(intentID)
	worker.SetTaskID(task.ID)
	recordOperatorFact := func() int64 {
		t.Helper()
		result := callGuardTool(t, worker.recordFact(), fmt.Sprintf(`{"summary":%q,"evidence":%q,"source":"operator_input","confidence":"observed","intent_id":%d}`, decision, decision, intentID))
		if result.IsError {
			t.Fatalf("record operator fact: %s", result.Flatten())
		}
		id, err := strconv.ParseInt(strings.TrimPrefix(result.Flatten(), "fact recorded: "), 10, 64)
		if err != nil {
			t.Fatalf("fact id from %q: %v", result.Flatten(), err)
		}
		return id
	}
	forged := recordOperatorFact() // no operator message exists yet; provenance is downgraded.
	blocked := callGuardTool(t, planner.proveGoal(), fmt.Sprintf(`{"goal_id":%d,"evidence_id":%d,"reason":"approve"}`, firstWorkflowGoal(t, store), forged))
	if !blocked.IsError {
		t.Fatal("model-generated operator approval was accepted")
	}

	if _, err := store.AppendActivity(db.Activity{NodeID: &intentID, Worker: "user", Kind: "user", Detail: decision, Summary: decision}); err != nil {
		t.Fatal(err)
	}
	acceptedFact := recordOperatorFact()
	goalID := firstWorkflowGoal(t, store)
	accepted := callGuardTool(t, planner.proveGoal(), fmt.Sprintf(`{"goal_id":%d,"evidence_id":%d,"reason":"operator approved"}`, goalID, acceptedFact))
	if accepted.IsError || nodeState(t, store, goalID) != "met" {
		t.Fatalf("recorded operator decision did not satisfy approval: %q", accepted.Flatten())
	}
}

func firstWorkflowGoal(t *testing.T, store *db.ExplorationStore) int64 {
	t.Helper()
	goals, err := store.ListByKind(db.KindGoal, 100)
	if err != nil || len(goals) == 0 {
		t.Fatalf("workflow goal: %+v %v", goals, err)
	}
	return goals[0].ID
}
