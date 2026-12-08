package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/workflow"
	actool "github.com/Autumn-27/norma/tool"
)

func workflowIntParam(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

func (s *Server) workflowFromToolSource(source string) (workflow.Definition, error) {
	if len(source) == 0 || len(source) > workflow.MaxDefinitionBytes {
		return workflow.Definition{}, fmt.Errorf("workflow source must be between 1 and %d bytes", workflow.MaxDefinitionBytes)
	}
	def, err := workflow.Parse([]byte(source))
	if err != nil {
		return workflow.Definition{}, err
	}
	if errs := s.validateWorkflowReferences(def); len(errs) != 0 {
		return workflow.Definition{}, errs
	}
	return def, nil
}

func (s *Server) toolListWorkflows() actool.CoreTool {
	return roTool("list_workflows", "List reusable ARTEX Workflows with their version, policy, and enabled state. This reads methodology definitions only; it does not create or execute tasks.", objSchema(map[string]any{"query": strParam("optional case-insensitive filter for name, id, description, or tag")}), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(in, &args)
		items, err := s.m.PG().ListWorkflowDefinitions()
		if err != nil {
			return actool.Errorf("workflow list failed: " + err.Error()), nil
		}
		query := strings.ToLower(strings.TrimSpace(args.Query))
		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			def := item.Definition
			searchable := strings.ToLower(item.WorkflowID + " " + item.Name + " " + item.Description + " " + strings.Join(def.Tags, " "))
			if query != "" && !strings.Contains(searchable, query) {
				continue
			}
			out = append(out, map[string]any{"id": item.ID, "workflow_id": item.WorkflowID, "name": item.Name, "description": item.Description, "version": def.Version, "mode": def.Policy.Mode, "enabled": def.Enabled, "objectives": len(def.Objectives), "tags": def.Tags})
		}
		return jsonResult(map[string]any{"workflows": out})
	})
}

func (s *Server) toolGetWorkflow() actool.CoreTool {
	return roTool("get_workflow", "Read one reusable Workflow definition by its numeric database id or stable workflow id.", objSchema(map[string]any{
		"id":          workflowIntParam("numeric Workflow record id"),
		"workflow_id": strParam("stable Workflow id; use this or id"),
	}), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			ID         int64  `json:"id"`
			WorkflowID string `json:"workflow_id"`
		}
		_ = json.Unmarshal(in, &args)
		var item *db.WorkflowDefinition
		var err error
		if args.ID > 0 {
			item, err = s.m.PG().GetWorkflowDefinition(args.ID)
		} else if strings.TrimSpace(args.WorkflowID) != "" {
			item, err = s.m.PG().GetWorkflowDefinitionByKey(strings.TrimSpace(args.WorkflowID))
		} else {
			return actool.Errorf("id or workflow_id is required"), nil
		}
		if err != nil {
			return actool.Errorf("workflow lookup failed: " + err.Error()), nil
		}
		if item == nil {
			return actool.Errorf(db.ErrWorkflowNotFound.Error()), nil
		}
		return jsonResult(item)
	})
}

func (s *Server) toolCreateWorkflow() actool.CoreTool {
	return wrTool("create_workflow", "Create a validated disabled Workflow draft. Provide a complete JSON or YAML definition in source. This does not publish or execute it.", objSchema(map[string]any{"source": strParam("complete artex/workflow/v1 YAML or JSON definition; maximum 512 KiB")}, "source"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			Source string `json:"source"`
		}
		_ = json.Unmarshal(in, &args)
		def, err := s.workflowFromToolSource(args.Source)
		if err != nil {
			return actool.Errorf("workflow validation failed: " + err.Error()), nil
		}
		def.Enabled = false
		item, err := s.m.PG().CreateWorkflowDefinition(def)
		if err != nil {
			return actool.Errorf("workflow draft creation failed: " + err.Error()), nil
		}
		return jsonResult(item)
	})
}

func (s *Server) toolUpdateWorkflow() actool.CoreTool {
	return wrTool("update_workflow", "Replace a disabled Workflow draft after full schema and capability validation. Enabled Workflows must be cloned first; existing tasks keep their immutable snapshots.", objSchema(map[string]any{
		"id": workflowIntParam("numeric Workflow record id"), "source": strParam("complete JSON or YAML definition using the same stable workflow id"),
	}, "id", "source"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			ID     int64  `json:"id"`
			Source string `json:"source"`
		}
		_ = json.Unmarshal(in, &args)
		current, err := s.m.PG().GetWorkflowDefinition(args.ID)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		if current == nil {
			return actool.Errorf(db.ErrWorkflowNotFound.Error()), nil
		}
		if current.Definition.Enabled {
			return actool.Errorf("enabled Workflows cannot be updated in place; clone it to create a draft"), nil
		}
		def, err := s.workflowFromToolSource(args.Source)
		if err != nil {
			return actool.Errorf("workflow validation failed: " + err.Error()), nil
		}
		def.Enabled = false
		item, err := s.m.PG().UpdateWorkflowDefinition(args.ID, def)
		if err != nil {
			return actool.Errorf("workflow update failed: " + err.Error()), nil
		}
		return jsonResult(item)
	})
}

func (s *Server) toolValidateWorkflow() actool.CoreTool {
	return roTool("validate_workflow", "Validate a JSON or YAML Workflow against the same schema and current ARTEX capability visibility used by the UI and task creation.", objSchema(map[string]any{"source": strParam("complete Workflow definition; maximum 512 KiB")}, "source"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			Source string `json:"source"`
		}
		_ = json.Unmarshal(in, &args)
		def, err := workflow.Parse([]byte(args.Source))
		if err != nil {
			return jsonResult(map[string]any{"valid": false, "errors": []string{err.Error()}})
		}
		errs := s.validateWorkflowReferences(def)
		if len(errs) > 0 {
			return jsonResult(map[string]any{"valid": false, "errors": errs, "definition": def})
		}
		return jsonResult(map[string]any{"valid": true, "errors": []string{}, "definition": def})
	})
}

func (s *Server) toolCloneWorkflow() actool.CoreTool {
	return wrTool("clone_workflow", "Clone an existing Workflow into a disabled draft with a new stable id and name.", objSchema(map[string]any{
		"id": workflowIntParam("numeric source Workflow record id"), "workflow_id": strParam("new unique stable Workflow id"), "name": strParam("new draft name"),
	}, "id", "workflow_id", "name"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			ID         int64  `json:"id"`
			WorkflowID string `json:"workflow_id"`
			Name       string `json:"name"`
		}
		_ = json.Unmarshal(in, &args)
		source, err := s.m.PG().GetWorkflowDefinition(args.ID)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		if source == nil {
			return actool.Errorf(db.ErrWorkflowNotFound.Error()), nil
		}
		def := source.Definition
		def.ID, def.Name, def.Version, def.Enabled = strings.TrimSpace(args.WorkflowID), strings.TrimSpace(args.Name), "1.0.0", false
		if errs := s.validateWorkflowReferences(def); len(errs) > 0 {
			return actool.Errorf(errs.Error()), nil
		}
		item, err := s.m.PG().CreateWorkflowDefinition(def)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		return jsonResult(item)
	})
}

func (s *Server) toolPublishWorkflow() actool.CoreTool {
	return wrTool("publish_workflow", "Enable a disabled Workflow only after revalidating its schema and current capability visibility. This changes availability for future tasks; attached task snapshots do not change.", objSchema(map[string]any{"id": workflowIntParam("numeric Workflow record id")}, "id"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(in, &args)
		item, err := s.m.PG().GetWorkflowDefinition(args.ID)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		if item == nil {
			return actool.Errorf(db.ErrWorkflowNotFound.Error()), nil
		}
		def := item.Definition
		if errs := s.validateWorkflowReferences(def); len(errs) > 0 {
			return actool.Errorf(errs.Error()), nil
		}
		def.Enabled = true
		updated, err := s.m.PG().UpdateWorkflowDefinition(args.ID, def)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		return jsonResult(updated)
	})
}

func (s *Server) toolGetTaskWorkflowStatus() actool.CoreTool {
	return roTool("get_task_workflow_status", "Read the derived objective state for a task with an attached Workflow. Does not report target coverage as a workflow percentage.", objSchema(map[string]any{"task_id": strParam("numeric task id")}, "task_id"), func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		var args struct {
			TaskID string `json:"task_id"`
		}
		_ = json.Unmarshal(in, &args)
		task, ok := s.m.Task(strings.TrimSpace(args.TaskID))
		if !ok {
			return actool.Errorf("task not found"), nil
		}
		if !task.HasWorkflow {
			return actool.Errorf("task has no attached Workflow"), nil
		}
		if task.WorkflowSnapshot == nil {
			return actool.Errorf("workflow snapshot unavailable: " + task.WorkflowLoadError), nil
		}
		id, _ := parseTaskID(task.ID)
		state, err := agent.WorkflowState(*task.WorkflowSnapshot, task.Store, id, s.m.dir, map[string]any{"workspace": "<this task's ARTEX workspace>", "description": task.Description, "goal": task.Goal})
		if err != nil {
			return actool.Errorf("workflow status unavailable: " + err.Error()), nil
		}
		return jsonResult(map[string]any{"workflow_id": task.WorkflowSnapshot.Definition.ID, "version": task.WorkflowSnapshot.Definition.Version, "mode": state.Mode, "state": state})
	})
}
