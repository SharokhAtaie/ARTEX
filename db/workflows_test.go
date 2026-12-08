package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/workflow"
)

func TestWorkflowDefinitionTaskSnapshotAndSecretInputs(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { d.Close() })

	suffix := time.Now().UnixNano()
	def := workflow.Definition{
		APIVersion: workflow.APIVersion, Schema: 1, ID: fmt.Sprintf("db-fixture-%d", suffix),
		Name: fmt.Sprintf("Workflow fixture %d", suffix), Description: "DB persistence fixture",
		Version: "1.0.0", Enabled: true, Policy: workflow.Policy{Mode: "adaptive"},
		Inputs: &workflow.ValueSchema{Type: "object", Required: []string{"workspace", "api_key"}, Properties: map[string]workflow.ValueSchema{
			"workspace": {Type: "string"}, "api_key": {Type: "string", Secret: true},
		}},
		Objectives: []workflow.Objective{{ID: "inventory", Name: "Inventory", Required: boolPtrDB(true), Outputs: map[string]workflow.Output{
			"manifest": {Artifact: "manifest.json"},
		}}},
	}
	created, err := d.CreateWorkflowDefinition(def)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, err := d.DeleteWorkflowDefinition(created.ID); cleanupErr(t, "workflow", err) })

	listed, err := d.ListWorkflowDefinitions()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) == 0 || listed[0].WorkflowID != def.ID {
		t.Fatalf("workflow missing from list: %+v", listed)
	}
	templates, err := d.ListTaskTemplates()
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range templates {
		if template.ID == created.ID {
			t.Fatal("workflow leaked into the task-template list")
		}
	}

	snapshot, err := workflow.NewTaskSnapshot(created.Definition, map[string]any{"workspace": "src", "api_key": "fixture-secret-value"})
	if err != nil {
		t.Fatal(err)
	}
	snapshotRaw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTaskWithOptions("workflow task", "inspect fixture", TaskCreateOptions{
		WorkflowDefinitionID: created.ID,
		WorkflowSnapshot:     snapshotRaw,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupErr(t, "workflow task", d.DeleteTask(task.ID)) })
	if !task.HasWorkflow {
		t.Fatal("created task does not report its attached workflow")
	}

	loaded, defID, err := d.GetTaskWorkflowSnapshot(task.ID)
	if err != nil || loaded == nil {
		t.Fatalf("GetTaskWorkflowSnapshot = %+v, %v", loaded, err)
	}
	if defID != created.ID || loaded.Definition.Version != "1.0.0" || loaded.Inputs["api_key"] != "fixture-secret-value" {
		t.Fatalf("workflow snapshot mismatch: definition=%d snapshot=%+v", defID, loaded)
	}
	var publicSnapshot []byte
	var encrypted string
	if err := d.QueryRow(`SELECT snapshot::text, secret_inputs FROM task_workflows WHERE task_id=$1`, task.ID).Scan(&publicSnapshot, &encrypted); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(publicSnapshot), "fixture-secret-value") || !isEncrypted(encrypted) {
		t.Fatalf("secret input was not separated and encrypted: snapshot=%s ciphertext=%q", publicSnapshot, encrypted)
	}
	ids, err := d.WorkflowTaskIDs(created.ID)
	if err != nil || len(ids) != 1 || ids[0] != task.ID {
		t.Fatalf("associated workflow task IDs = %v, %v", ids, err)
	}

	goals, err := d.Exploration(task.ExplorationID).ListByKind(KindGoal, 100)
	if err != nil || len(goals) != 1 {
		t.Fatalf("workflow goal nodes = %d, %v", len(goals), err)
	}
	var payload map[string]any
	if err := json.Unmarshal(goals[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["workflow_objective_id"] != "inventory" || goals[0].Origin != "workflow" {
		t.Fatalf("objective goal not server-associated: %+v %v", goals[0], payload)
	}

	updated := created.Definition
	updated.Version = "1.1.0"
	if _, err := d.UpdateWorkflowDefinition(created.ID, updated); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = d.GetTaskWorkflowSnapshot(task.ID)
	if err != nil || loaded.Definition.Version != "1.0.0" {
		t.Fatalf("editing reusable workflow changed task snapshot: version=%v err=%v", loaded.Definition.Version, err)
	}

	if _, err := d.CreateWorkflowDefinition(def); !errors.Is(err, ErrWorkflowConflict) {
		t.Fatalf("duplicate workflow error = %v", err)
	}
}

func boolPtrDB(v bool) *bool { return &v }
