package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/workflow"
	actool "github.com/Autumn-27/norma/tool"
)

func TestAutoWorkflowToolsUseTheSameValidationAndDraftLifecycle(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir(), WithSandbox(nil, "off"))
	defer stopTestServer(t, s, cancel)

	expected := map[string]bool{
		"list_workflows": true, "get_workflow": true, "create_workflow": true, "update_workflow": true,
		"validate_workflow": true, "clone_workflow": true, "publish_workflow": true, "get_task_workflow_status": true,
	}
	for _, tool := range s.platformTools() {
		if expected[tool.Name()] {
			expected[tool.Name()] = false
		}
	}
	for name, missing := range expected {
		if missing {
			t.Fatalf("Auto platform tool %q is not registered", name)
		}
		row, err := m.PG().GetTool(name)
		if err != nil || row == nil {
			t.Fatalf("Auto tool registry row %q: %+v %v", name, row, err)
		}
		if !containsStringValue(row.Agents, "auto") {
			t.Fatalf("Auto tool %q is not bound to Auto: %v", name, row.Agents)
		}
	}

	def := workflow.Definition{APIVersion: workflow.APIVersion, Schema: 1, ID: fmt.Sprintf("auto-%d", time.Now().UnixNano()), Name: "Auto draft fixture", Description: "draft created through Auto tools", Version: "1.0.0", Enabled: true, Policy: workflow.Policy{Mode: "adaptive"}, Objectives: []workflow.Objective{{ID: "review", Name: "Review", Required: boolHTTPPtr(true)}}}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, input any) string {
		t.Helper()
		var tool actool.CoreTool
		for _, candidate := range s.platformTools() {
			if candidate.Name() == name {
				tool = candidate
				break
			}
		}
		if tool == nil {
			t.Fatalf("missing platform tool %s", name)
		}
		encoded, _ := json.Marshal(input)
		result, err := tool.Call(context.Background(), encoded, nil)
		if err != nil {
			t.Fatalf("%s transport error: %v", name, err)
		}
		if result.IsError {
			t.Fatalf("%s refused: %s", name, result.Flatten())
		}
		return result.Flatten()
	}
	createdRaw := call("create_workflow", map[string]any{"source": string(raw)})
	var created db.WorkflowDefinition
	if err := json.Unmarshal([]byte(createdRaw), &created); err != nil {
		t.Fatalf("decode create_workflow result %q: %v", createdRaw, err)
	}
	t.Cleanup(func() { _, _ = m.PG().DeleteWorkflowDefinition(created.ID) })
	if created.Definition.Enabled {
		t.Fatal("Auto created a published workflow instead of a disabled draft")
	}
	if !strings.Contains(call("validate_workflow", map[string]any{"source": string(raw)}), `"valid":true`) {
		t.Fatal("Auto validation did not return valid=true")
	}
	if _, err := m.PG().GetWorkflowDefinition(created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PG().DeleteWorkflowDefinition(created.ID); err != nil {
		t.Fatal(err)
	}
	def.Enabled = false
	if _, err := m.PG().CreateWorkflowDefinition(def); err != nil {
		t.Fatal(err)
	}
	draft, err := m.PG().GetWorkflowDefinitionByKey(def.ID)
	if err != nil || draft == nil {
		t.Fatalf("reload workflow: %+v %v", draft, err)
	}
	created = *draft
	if strings.Contains(call("get_workflow", map[string]any{"id": created.ID}), `"workflow_id":"`+def.ID+`"`) == false {
		t.Fatal("Auto get_workflow did not return the definition")
	}
	call("publish_workflow", map[string]any{"id": created.ID})
	published, err := m.PG().GetWorkflowDefinition(created.ID)
	if err != nil || published == nil || !published.Definition.Enabled {
		t.Fatalf("workflow was not published: %+v %v", published, err)
	}
	updated := published.Definition
	updated.Version = "1.0.1"
	updatedRaw, _ := json.Marshal(updated)
	result, err := s.toolUpdateWorkflow().Call(context.Background(), mustJSON(map[string]any{"id": created.ID, "source": string(updatedRaw)}), nil)
	if err != nil || !result.IsError || !strings.Contains(result.Flatten(), "clone it") {
		t.Fatalf("Auto updated an enabled definition: %s %v", result.Flatten(), err)
	}
	cloneRaw := call("clone_workflow", map[string]any{"id": created.ID, "workflow_id": def.ID + "-copy", "name": "Auto draft copy"})
	var clone db.WorkflowDefinition
	if err := json.Unmarshal([]byte(cloneRaw), &clone); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.PG().DeleteWorkflowDefinition(clone.ID) })
	if clone.Definition.Enabled {
		t.Fatal("Auto clone must remain a draft")
	}
}
