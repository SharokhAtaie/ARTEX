package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/workflow"
)

func TestWorkflowTaskRetainsExistingTargetGate(t *testing.T) {
	g := newGateServer(t)
	on := true
	definition := workflow.Definition{
		APIVersion: workflow.APIVersion, Schema: 1, ID: fmt.Sprintf("target-gate-%d", time.Now().UnixNano()),
		Name: "Workflow target gate fixture", Description: "Keep the existing worker target gate enabled",
		Goal:    "[targetless] Verify the local fixture through the existing guarded worker path",
		Version: "1.0.0", Enabled: true, Policy: workflow.Policy{Mode: "strict"},
		Objectives: []workflow.Objective{{ID: "probe", Name: "Probe", Required: boolHTTPPtr(true)}},
	}
	stored, err := g.m.PG().CreateWorkflowDefinition(definition)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = g.m.PG().DeleteWorkflowDefinition(stored.ID) })
	snapshot, err := workflow.NewTaskSnapshot(stored.Definition, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	task, err := g.m.CreateTaskWithOptions("workflow target gate fixture", definition.Goal, db.TaskCreateOptions{
		TargetGate: &on, WorkflowDefinitionID: stored.ID, WorkflowSnapshot: raw,
	})
	if err != nil {
		t.Fatal(err)
	}
	g.cleanupTask(t, task.ID)
	task, ok := g.m.Task(task.ID)
	if !ok || !task.HasWorkflow || task.WorkflowSnapshot == nil || !task.targetGate.Load() {
		t.Fatalf("workflow task did not retain its snapshot and target gate: task=%+v", task)
	}
	if _, err := task.Store.AddIntent(map[string]any{
		"summary": "probe the controlled local endpoint", "workflow_id": definition.ID,
		"workflow_version": definition.Version, "workflow_objective_id": "probe",
	}, 5, nil, "planner"); err != nil {
		t.Fatal(err)
	}
	srv, hits, host, port := countingServer(t)
	tool := g.s.buildCustomTool(&db.Tool{
		Key: "workflow_probe", Kind: "http", Schema: json.RawMessage(`{"type":"object","properties":{}}`),
		Exec: execJSON(t, map[string]any{"method": "GET", "url": srv.URL + "/workflow-probe"}),
	})
	out, isErr := callTool(t, tool, gatedCtx(task, 0), `{}`, nil)
	if !isErr || !strings.Contains(out, "TARGET_APPROVAL_PENDING") || hits.Load() != 0 {
		t.Fatalf("workflow worker tool bypassed target approval: error=%v out=%q requests=%d", isErr, out, hits.Load())
	}
	key := net.JoinHostPort(host, port)
	_, toolName, input, found := openTargetRequest(t, g.m.PG(), task.ID, key)
	if !found || toolName != "workflow_probe" || !strings.Contains(input, srv.URL) {
		t.Fatalf("workflow target approval was not recorded: found=%v tool=%q input=%q", found, toolName, input)
	}
}

func TestWorkflowHTTPCRUDImportExportAndTaskAttachment(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir(), WithSandbox(nil, "off"))
	defer stopTestServer(t, s, cancel)
	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, target string, body any) (int, map[string]any, *httptest.ResponseRecorder) {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, target, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var value map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &value)
		return rec.Code, value, rec
	}

	suffix := time.Now().UnixNano()
	def := workflow.Definition{
		APIVersion: workflow.APIVersion, Schema: 1, ID: fmt.Sprintf("http-%d", suffix),
		Name: fmt.Sprintf("HTTP workflow %d", suffix), Description: "authenticated workflow fixture",
		Goal: "[targetless] Complete the controlled local workflow and record every required stage output", Version: "1.0.0", Enabled: true,
		Policy:     workflow.Policy{Mode: "adaptive"},
		Objectives: []workflow.Objective{{ID: "inventory", Name: "Inventory", Required: boolHTTPPtr(true)}},
	}
	code, created, _ := do(http.MethodPost, "/api/workflows", def)
	if code != http.StatusCreated {
		t.Fatalf("create workflow status=%d body=%v", code, created)
	}
	definitionID := int64(created["id"].(float64))
	t.Cleanup(func() { _, _ = m.PG().DeleteWorkflowDefinition(definitionID) })

	code, validated, _ := do(http.MethodPost, "/api/workflows/validate", def)
	if code != http.StatusOK || validated["valid"] != true {
		t.Fatalf("validate status=%d body=%v", code, validated)
	}
	bad := def
	bad.ID += "-bad"
	bad.Name += " invalid"
	bad.Objectives = append([]workflow.Objective(nil), def.Objectives...)
	bad.Objectives[0].Capabilities.RequiredTools = []string{"tool-that-does-not-exist"}
	code, invalid, _ := do(http.MethodPost, "/api/workflows/validate", bad)
	if code != http.StatusOK || invalid["valid"] != false || len(invalid["errors"].([]any)) == 0 {
		t.Fatalf("invalid capability validation=%d %v", code, invalid)
	}
	missingPredicateTool := def
	missingPredicateTool.ID += "-predicate"
	missingPredicateTool.Name += " predicate"
	missingPredicateTool.Objectives = append([]workflow.Objective(nil), def.Objectives...)
	missingPredicateTool.Objectives[0].Completion = &workflow.Predicate{Type: "tool_execution_succeeded", Tool: "tool-that-does-not-exist"}
	code, invalid, _ = do(http.MethodPost, "/api/workflows/validate", missingPredicateTool)
	if code != http.StatusOK || invalid["valid"] != false || len(invalid["errors"].([]any)) == 0 {
		t.Fatalf("missing predicate tool validation=%d %v", code, invalid)
	}

	code, fetched, _ := do(http.MethodGet, fmt.Sprintf("/api/workflows/%d", definitionID), nil)
	if code != http.StatusOK || fetched["workflow_id"] != def.ID {
		t.Fatalf("get workflow status=%d body=%v", code, fetched)
	}
	code, _, exported := do(http.MethodGet, fmt.Sprintf("/api/workflows/%d/export?format=yaml", definitionID), nil)
	if code != http.StatusOK || !strings.Contains(exported.Body.String(), "api_version: artex/workflow/v1") {
		t.Fatalf("export status=%d body=%q", code, exported.Body.String())
	}
	code, associated, _ := do(http.MethodGet, fmt.Sprintf("/api/workflows/%d/tasks", definitionID), nil)
	if code != http.StatusOK || associated["task_ids"] == nil {
		t.Fatalf("workflow tasks status=%d body=%v", code, associated)
	}

	code, task, _ := do(http.MethodPost, "/api/tasks", map[string]any{
		"description": "controlled workflow task", "workflow_id": definitionID,
		"workflow_inputs": map[string]any{}, "workflow_mode": "strict",
	})
	if code != http.StatusCreated || task["has_workflow"] != true {
		t.Fatalf("workflow task create status=%d body=%v", code, task)
	}
	seedCode, seedResponse, _ := do(http.MethodPost, "/api/tasks", map[string]any{"description": "seed bypass fixture", "goal": def.Goal, "workflow_id": definitionID, "seed_first_intent": true})
	if seedCode != http.StatusBadRequest || !strings.Contains(seedResponse["error"].(string), "planner") {
		t.Fatalf("workflow seed-first-intent bypass status=%d body=%v", seedCode, seedResponse)
	}
	taskID := task["id"].(string)
	taskNum, err := parseTaskID(taskID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.PG().DeleteTask(taskNum) })

	code, status, _ := do(http.MethodGet, "/api/tasks/"+taskID+"/workflow", nil)
	if code != http.StatusOK {
		t.Fatalf("workflow status endpoint returned %d: %v", code, status)
	}
	state, ok := status["state"].(map[string]any)
	if !ok || state["workflow_id"] != def.ID || state["satisfied"] != false || status["mode"] != "strict" {
		t.Fatalf("unexpected attached workflow status: %v", status)
	}
	workflowTask, ok := m.Task(taskID)
	if !ok {
		t.Fatal("workflow task was not retained by the manager")
	}
	if reply := s.fallbackChat(workflowTask, "intent inspect the supplied fixture"); !strings.Contains(reply, "planner hint") {
		t.Fatalf("fallback steering reply=%q", reply)
	}
	if active, err := workflowTask.Store.HasActiveIntent(); err != nil || active {
		t.Fatalf("workflow fallback created a direct intent: active=%v err=%v", active, err)
	}
	if hints, err := workflowTask.Store.ListByKind(db.KindHint, 10); err != nil || len(hints) != 1 {
		t.Fatalf("workflow fallback hint nodes=%d err=%v", len(hints), err)
	}
	code, waiver, _ := do(http.MethodPost, "/api/tasks/"+taskID+"/workflow/objectives/inventory/waive", map[string]any{"reason": "The operator explicitly accepts this controlled local test limitation."})
	if code != http.StatusOK || waiver["waived"] != true {
		t.Fatalf("objective waiver status=%d body=%v", code, waiver)
	}
	code, status, _ = do(http.MethodGet, "/api/tasks/"+taskID+"/workflow", nil)
	state, _ = status["state"].(map[string]any)
	if code != http.StatusOK || state["satisfied"] != true {
		t.Fatalf("waiver was not reflected in derived status: code=%d status=%v", code, status)
	}
	objectives, _ := state["objectives"].([]any)
	if len(objectives) != 1 || objectives[0].(map[string]any)["status"] != "waived" {
		t.Fatalf("waiver state=%v", objectives)
	}
	waiverInfo, _ := objectives[0].(map[string]any)["waiver"].(map[string]any)
	if waiverInfo["actor"] != "ARTEX" || waiverInfo["reason"] != "The operator explicitly accepts this controlled local test limitation." {
		t.Fatalf("waiver audit details missing: %+v", objectives[0])
	}

	updated := def
	updated.Version = "1.1.0"
	code, response, _ := do(http.MethodPut, fmt.Sprintf("/api/workflows/%d", definitionID), updated)
	if code != http.StatusConflict || !strings.Contains(response["error"].(string), "disabled") {
		t.Fatalf("published workflow edit status=%d body=%v", code, response)
	}
	disabled := def
	disabled.Enabled = false
	updated.Enabled = false
	code, _, _ = do(http.MethodPut, fmt.Sprintf("/api/workflows/%d", definitionID), disabled)
	if code != http.StatusOK {
		t.Fatalf("disable workflow status=%d", code)
	}
	code, _, _ = do(http.MethodPut, fmt.Sprintf("/api/workflows/%d", definitionID), updated)
	if code != http.StatusOK {
		t.Fatalf("draft workflow update status=%d", code)
	}
	if current, _, err := m.PG().GetTaskWorkflowSnapshot(taskNum); err != nil || current == nil || current.Definition.Version != "1.0.0" {
		t.Fatalf("active task snapshot changed after workflow edit: %+v err=%v", current, err)
	}

	code, _, _ = do(http.MethodDelete, fmt.Sprintf("/api/workflows/%d", definitionID), nil)
	if code != http.StatusOK {
		t.Fatalf("workflow delete status=%d", code)
	}
	if current, _, err := m.PG().GetTaskWorkflowSnapshot(taskNum); err != nil || current == nil {
		t.Fatalf("deleting reusable workflow changed task snapshot: snapshot=%+v err=%v", current, err)
	}
}

func TestWorkflowYAMLImportAndTaskInputValidation(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir(), WithSandbox(nil, "off"))
	defer stopTestServer(t, s, cancel)
	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	suffix := time.Now().UnixNano()
	yaml := fmt.Sprintf("api_version: artex/workflow/v1\nschema_version: 1\nid: import-%d\nname: Imported workflow %d\ndescription: imported fixture\ngoal: Complete imported fixture\nversion: 1.0.0\nenabled: true\npolicy:\n  mode: strict\ninputs:\n  type: object\n  required: [depth]\n  properties:\n    depth:\n      type: string\n      enum: [standard, deep]\nobjectives:\n  - id: analyze\n    name: Analyze\n    required: true\n", suffix, suffix)
	req := httptest.NewRequest(http.MethodPost, "/api/workflows/import", bytes.NewBufferString(fmt.Sprintf("{\"source\":%s}", mustJSON(yaml))))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("YAML import status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id := int64(created["id"].(float64))
	t.Cleanup(func() { _, _ = m.PG().DeleteWorkflowDefinition(id) })

	badInput := map[string]any{"description": "bad input", "workflow_id": id, "workflow_inputs": map[string]any{"depth": "wide"}}
	data, _ := json.Marshal(badInput)
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "allowed values") {
		t.Fatalf("invalid input status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func boolHTTPPtr(v bool) *bool { return &v }

func TestJSReviewWorkflowExampleCapabilitiesResolve(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir(), WithSandbox(nil, "off"))
	defer stopTestServer(t, s, cancel)
	raw, err := os.ReadFile("../docs/examples/js-review.workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if errs := s.validateWorkflowReferences(definition); len(errs) != 0 {
		t.Fatalf("js-review example has unavailable capabilities: %v", errs)
	}
}
