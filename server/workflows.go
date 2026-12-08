package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/mcphttp"
	"github.com/Autumn-27/artex/workflow"
	actool "github.com/Autumn-27/norma/tool"
)

const maxWorkflowRequestBytes = workflow.MaxDefinitionBytes + 64<<10

type workflowRequestEnvelope struct {
	Source     string          `json:"source"`
	Definition json.RawMessage `json:"definition"`
}

func readWorkflowDefinitionRequest(w http.ResponseWriter, r *http.Request, envelope bool) (workflow.Definition, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return workflow.Definition{}, fmt.Errorf("workflow request exceeds %d bytes", maxWorkflowRequestBytes)
		}
		return workflow.Definition{}, err
	}
	if envelope && len(body) > 0 && body[0] == '{' {
		var fields map[string]json.RawMessage
		if json.Unmarshal(body, &fields) == nil {
			if raw, ok := fields["source"]; ok {
				var source string
				if err := json.Unmarshal(raw, &source); err != nil {
					return workflow.Definition{}, errors.New("source must be a string")
				}
				return workflow.Parse([]byte(source))
			}
			if raw, ok := fields["definition"]; ok {
				return workflow.Parse(raw)
			}
		}
	}
	return workflow.Parse(body)
}

func writeWorkflowError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrWorkflowNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, db.ErrWorkflowConflict), errors.Is(err, db.ErrWorkflowPublished):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, db.ErrWorkflowDisabled), errors.Is(err, db.ErrWorkflowInvalid), errors.Is(err, db.ErrWorkflowSnapshot):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) validateWorkflowReferences(def workflow.Definition) workflow.ValidationErrors {
	errs := workflow.Validate(def)
	if len(errs) != 0 {
		return errs
	}
	pg := s.m.PG()
	worker, err := pg.GetAgentByKey("worker")
	if err != nil || worker == nil || !worker.Enabled {
		return append(errs, workflow.FieldError{Field: "capabilities", Message: "the ARTEX worker agent is missing or disabled"})
	}
	tools, err := pg.ListTools()
	if err != nil {
		return append(errs, workflow.FieldError{Field: "capabilities.tools", Message: "tool registry could not be read"})
	}
	toolByName := make(map[string]*db.Tool, len(tools))
	for _, tool := range tools {
		toolByName[tool.Key] = tool
	}
	builtinNames := map[string]bool{}
	for _, tool := range agent.NewToolSet(nil, "worker").WorkerTools() {
		builtinNames[tool.Name()] = true
	}
	for _, tool := range actool.DefaultTools() {
		if tool.Name() != "MultiEdit" && tool.Name() != "Glob" && tool.Name() != "Grep" {
			builtinNames[tool.Name()] = true
		}
	}
	visibleSkillNames, err := pg.AgentSkillNames(worker.ID)
	if err != nil {
		return append(errs, workflow.FieldError{Field: "capabilities.skills", Message: "worker skill visibility could not be read"})
	}
	visibleSkills := make(map[string]bool, len(visibleSkillNames))
	for _, name := range visibleSkillNames {
		visibleSkills[name] = true
	}
	registry, err := loadSkillsConfined(s.skillDir)
	if err != nil {
		return append(errs, workflow.FieldError{Field: "capabilities.skills", Message: "skill registry could not be read safely"})
	}
	allSkills := map[string]map[string]bool{}
	for _, skill := range registry.List() {
		if skill.Dir == "" {
			continue
		}
		name := filepath.Base(skill.Dir)
		mcpNames := map[string]bool{}
		for _, name := range skill.MCPs {
			mcpNames[name] = true
		}
		allSkills[name] = mcpNames
	}
	mcpServers, err := pg.ListMCP()
	if err != nil {
		return append(errs, workflow.FieldError{Field: "capabilities.mcp_servers", Message: "MCP registry could not be read"})
	}
	visibleMCPIDs, err := pg.AgentVisible(worker.ID, "mcp")
	if err != nil {
		return append(errs, workflow.FieldError{Field: "capabilities.mcp_servers", Message: "worker MCP visibility could not be read"})
	}
	visibleMCP := map[int64]bool{}
	for _, id := range visibleMCPIDs {
		visibleMCP[id] = true
	}
	mcpByName := make(map[string]*db.MCPServer, len(mcpServers))
	for _, server := range mcpServers {
		mcpByName[server.Name] = server
	}
	for _, objective := range def.Objectives {
		for _, agentKey := range objective.Capabilities.Agents {
			configured, err := pg.GetAgentByKey(agentKey)
			if err != nil || configured == nil || !configured.Enabled {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.agents", Message: fmt.Sprintf("agent %q is missing or disabled", agentKey)})
			}
		}
		for _, skillName := range append(append([]string{}, objective.Capabilities.Skills...), objective.Capabilities.RequiredSkills...) {
			if !visibleSkills[skillName] {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.skills", Message: fmt.Sprintf("skill %q is not visible to ARTEX's worker agent", skillName)})
				continue
			}
			if _, ok := allSkills[skillName]; !ok {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.skills", Message: fmt.Sprintf("skill %q is unavailable on disk", skillName)})
			}
		}
		referencedTools := append(append([]string{}, objective.Capabilities.Tools...), objective.Capabilities.RequiredTools...)
		referencedTools = append(referencedTools, workflowPredicateTools(objective.Completion)...)
		seenReferencedTools := map[string]bool{}
		for _, toolName := range referencedTools {
			if seenReferencedTools[toolName] {
				continue
			}
			seenReferencedTools[toolName] = true
			if tool, ok := toolByName[toolName]; ok {
				if !tool.Enabled {
					errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.tools", Message: fmt.Sprintf("tool %q is disabled", toolName)})
				} else if !containsStringValue(tool.Agents, "worker") {
					errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.tools", Message: fmt.Sprintf("tool %q is not visible to ARTEX's worker agent", toolName)})
				}
				continue
			}
			if builtinNames[toolName] {
				continue
			}
			server, toolNamePart := mcpToolServer(toolName, mcpServers)
			if server == nil || !containsStringValue(server.Tools, toolNamePart) {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.tools", Message: fmt.Sprintf("tool %q is missing from the built-in, custom-tool, and MCP registries", toolName)})
				continue
			}
			if !server.Enabled || !workflowMCPVisible(server, visibleMCP, visibleSkills, objective, allSkills) {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.tools", Message: fmt.Sprintf("MCP tool %q is disabled or inaccessible to the worker; workflow references do not grant visibility", toolName)})
			}
		}
		for _, name := range objective.Capabilities.MCPServers {
			server := mcpByName[name]
			if server == nil || !server.Enabled || !workflowMCPVisible(server, visibleMCP, visibleSkills, objective, allSkills) {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.mcp_servers", Message: fmt.Sprintf("MCP server %q is missing, disabled, or inaccessible to the worker", name)})
			}
		}
		for _, name := range objective.Capabilities.MCPTools {
			server, toolName := mcpToolServer(name, mcpServers)
			if server == nil || !containsStringValue(server.Tools, toolName) {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.mcp_tools", Message: fmt.Sprintf("MCP tool %q is unavailable", name)})
			} else if !server.Enabled || !workflowMCPVisible(server, visibleMCP, visibleSkills, objective, allSkills) {
				errs = append(errs, workflow.FieldError{ObjectiveID: objective.ID, Field: "capabilities.mcp_tools", Message: fmt.Sprintf("MCP tool %q is inaccessible to the worker; workflow references do not grant visibility", name)})
			}
		}
	}
	return errs
}

func containsStringValue(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func workflowPredicateTools(predicate *workflow.Predicate) []string {
	if predicate == nil {
		return nil
	}
	var tools []string
	if predicate.Type == "tool_execution_succeeded" && strings.TrimSpace(predicate.Tool) != "" {
		tools = append(tools, predicate.Tool)
	}
	for i := range predicate.Children {
		tools = append(tools, workflowPredicateTools(&predicate.Children[i])...)
	}
	return tools
}

func mcpToolServer(fullName string, servers []*db.MCPServer) (*db.MCPServer, string) {
	for _, server := range servers {
		prefix := mcphttp.ToolName(server.Name, "")
		if strings.HasPrefix(fullName, prefix) {
			return server, strings.TrimPrefix(fullName, prefix)
		}
	}
	return nil, ""
}

func workflowMCPVisible(server *db.MCPServer, visible map[int64]bool, visibleSkills map[string]bool, objective workflow.Objective, skills map[string]map[string]bool) bool {
	skillGated := false
	for skillName := range visibleSkills {
		if skills[skillName][server.Name] {
			skillGated = true
			break
		}
	}
	if !skillGated {
		return visible[server.ID]
	}
	for _, skillName := range append(append([]string{}, objective.Capabilities.Skills...), objective.Capabilities.RequiredSkills...) {
		if skills[skillName][server.Name] {
			return true
		}
	}
	return false
}

func (s *Server) listWorkflows(w http.ResponseWriter, _ *http.Request) {
	items, err := s.m.PG().ListWorkflowDefinitions()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": items})
}

func (s *Server) getWorkflow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid workflow id")
		return
	}
	item, err := s.m.PG().GetWorkflowDefinition(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if item == nil {
		writeErr(w, http.StatusNotFound, db.ErrWorkflowNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) validateWorkflow(w http.ResponseWriter, r *http.Request) {
	def, err := readWorkflowDefinitionRequest(w, r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	errs := s.validateWorkflowReferences(def)
	writeJSON(w, http.StatusOK, map[string]any{"valid": len(errs) == 0, "errors": errs, "definition": def})
}

func (s *Server) createWorkflow(w http.ResponseWriter, r *http.Request) {
	def, err := readWorkflowDefinitionRequest(w, r, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if errs := s.validateWorkflowReferences(def); len(errs) != 0 {
		writeErr(w, http.StatusBadRequest, errs.Error())
		return
	}
	item, err := s.m.PG().CreateWorkflowDefinition(def)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) updateWorkflow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid workflow id")
		return
	}
	def, err := readWorkflowDefinitionRequest(w, r, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	current, err := s.m.PG().GetWorkflowDefinition(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if current == nil {
		writeErr(w, http.StatusNotFound, db.ErrWorkflowNotFound.Error())
		return
	}
	if current.Definition.Enabled {
		before := current.Definition
		before.Enabled = def.Enabled
		if !reflect.DeepEqual(before, def) {
			writeWorkflowError(w, db.ErrWorkflowPublished)
			return
		}
	}
	if errs := s.validateWorkflowReferences(def); len(errs) != 0 {
		writeErr(w, http.StatusBadRequest, errs.Error())
		return
	}
	item, err := s.m.PG().UpdateWorkflowDefinition(id, def)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) importWorkflow(w http.ResponseWriter, r *http.Request) {
	def, err := readWorkflowDefinitionRequest(w, r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if errs := s.validateWorkflowReferences(def); len(errs) != 0 {
		writeErr(w, http.StatusBadRequest, errs.Error())
		return
	}
	item, err := s.m.PG().CreateWorkflowDefinition(def)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) cloneWorkflow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid workflow id")
		return
	}
	var req struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad clone request: "+err.Error())
		return
	}
	source, err := s.m.PG().GetWorkflowDefinition(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if source == nil {
		writeErr(w, http.StatusNotFound, db.ErrWorkflowNotFound.Error())
		return
	}
	clone := source.Definition
	clone.ID = strings.TrimSpace(req.ID)
	clone.Name = strings.TrimSpace(req.Name)
	clone.Enabled = false
	clone.Version = "1.0.0"
	if errs := s.validateWorkflowReferences(clone); len(errs) != 0 {
		writeErr(w, http.StatusBadRequest, errs.Error())
		return
	}
	item, err := s.m.PG().CreateWorkflowDefinition(clone)
	if err != nil {
		writeWorkflowError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) deleteWorkflow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid workflow id")
		return
	}
	deleted, err := s.m.PG().DeleteWorkflowDefinition(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeErr(w, http.StatusNotFound, db.ErrWorkflowNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) workflowTasks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid workflow id")
		return
	}
	if item, err := s.m.PG().GetWorkflowDefinition(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	} else if item == nil {
		writeErr(w, http.StatusNotFound, db.ErrWorkflowNotFound.Error())
		return
	}
	ids, err := s.m.PG().WorkflowTaskIDs(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]string, len(ids))
	for i, taskID := range ids {
		out[i] = i64s(taskID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_ids": out})
}

func (s *Server) exportWorkflow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid workflow id")
		return
	}
	item, err := s.m.PG().GetWorkflowDefinition(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if item == nil {
		writeErr(w, http.StatusNotFound, db.ErrWorkflowNotFound.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "yaml"
	}
	var body []byte
	var contentType string
	switch format {
	case "yaml", "yml":
		body, err = workflow.MarshalYAML(item.Definition)
		contentType = "application/yaml; charset=utf-8"
	case "json":
		body, err = workflow.MarshalJSON(item.Definition)
		contentType = "application/json; charset=utf-8"
	default:
		writeErr(w, http.StatusBadRequest, "format must be yaml or json")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+item.WorkflowID+`.workflow.`+format+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) exportWorkflowDefinition(w http.ResponseWriter, r *http.Request) {
	def, err := readWorkflowDefinitionRequest(w, r, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if errs := workflow.Validate(def); len(errs) != 0 {
		writeErr(w, http.StatusBadRequest, errs.Error())
		return
	}
	var body []byte
	var contentType string
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	switch format {
	case "yaml", "yml":
		body, err = workflow.MarshalYAML(def)
		contentType = "application/yaml; charset=utf-8"
	case "", "json":
		body, err = workflow.MarshalJSON(def)
		contentType = "application/json; charset=utf-8"
	default:
		writeErr(w, http.StatusBadRequest, "format must be yaml or json")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+def.ID+`.workflow.`+format+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) taskWorkflowStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid task id")
		return
	}
	task, exists := s.m.Task(i64s(id))
	if !exists {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	if !task.HasWorkflow {
		writeErr(w, http.StatusNotFound, "task has no attached workflow")
		return
	}
	if task.WorkflowSnapshot == nil {
		writeJSON(w, http.StatusOK, map[string]any{"available": false, "error": task.WorkflowLoadError})
		return
	}
	state, err := agent.WorkflowState(*task.WorkflowSnapshot, task.Store, id, s.m.dir, map[string]any{"workspace": "<this task's ARTEX workspace>", "description": task.Description, "goal": task.Goal})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "workflow status could not be evaluated: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available": true, "workflow_id": task.WorkflowSnapshot.Definition.ID,
		"name": task.WorkflowSnapshot.Definition.Name, "version": task.WorkflowSnapshot.Definition.Version,
		"mode": state.Mode, "state": state,
	})
}

func (s *Server) waiveTaskWorkflowObjective(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid task id")
		return
	}
	task, exists := s.m.Task(i64s(taskID))
	if !exists {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	if !task.HasWorkflow || task.WorkflowSnapshot == nil {
		if task.WorkflowLoadError != "" {
			writeErr(w, http.StatusConflict, "workflow snapshot unavailable: "+task.WorkflowLoadError)
		} else {
			writeErr(w, http.StatusConflict, "task has no available workflow snapshot")
		}
		return
	}
	objectiveID := strings.TrimSpace(r.PathValue("objective_id"))
	var objective *workflow.Objective
	for i := range task.WorkflowSnapshot.Definition.Objectives {
		if task.WorkflowSnapshot.Definition.Objectives[i].ID == objectiveID {
			objective = &task.WorkflowSnapshot.Definition.Objectives[i]
			break
		}
	}
	if objective == nil || !objective.IsRequired() {
		writeErr(w, http.StatusBadRequest, "only an applicable mandatory objective can be waived")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad waiver request: "+err.Error())
		return
	}
	actor := s.approver(r)
	if actor == "" {
		writeErr(w, http.StatusUnauthorized, "operator identity unavailable")
		return
	}
	if !s.engine.beginTaskOperation(task.ID) {
		writeErr(w, http.StatusConflict, "task is closing; retry the waiver")
		return
	}
	defer s.engine.decInflight(task.ID)
	activity, err := task.Store.WaiveWorkflowObjective(task.WorkflowSnapshot.Definition.ID, task.WorkflowSnapshot.Definition.Version, objectiveID, actor, req.Reason)
	if err != nil {
		if errors.Is(err, db.ErrWorkflowWaiverNotOpen) || errors.Is(err, db.ErrWorkflowWaiverExists) {
			writeErr(w, http.StatusConflict, err.Error())
		} else if errors.Is(err, db.ErrWorkflowWaiverInvalid) {
			writeErr(w, http.StatusBadRequest, err.Error())
		} else {
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if bc := s.engine.Broadcaster(); bc != nil {
		bc.Publish(task.ID, activity)
	}
	if !isTerminalStatus(task.lifecycleSnapshot().Status) {
		task.Notify()
	}
	writeJSON(w, http.StatusOK, map[string]any{"objective_id": objectiveID, "waived": true, "activity": activity})
}

func (s *Server) workflowCapabilitySummary(w http.ResponseWriter, _ *http.Request) {
	pg := s.m.PG()
	agents, err := pg.ListAgents()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tools, err := pg.ListTools()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	mcps, err := pg.ListMCP()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	registry, err := loadSkillsConfined(s.skillDir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "skill registry could not be read safely")
		return
	}
	toolSummary := make([]map[string]any, 0, len(tools))
	seenTool := map[string]bool{}
	for _, tool := range tools {
		seenTool[tool.Key] = true
		toolSummary = append(toolSummary, map[string]any{"key": tool.Key, "system": tool.System, "enabled": tool.Enabled, "kind": tool.Kind, "agents": tool.Agents, "description": tool.Description})
	}
	workerTools := append(agent.NewToolSet(nil, "worker").WorkerTools(), actool.DefaultTools()...)
	for _, tool := range workerTools {
		if seenTool[tool.Name()] || tool.Name() == "MultiEdit" || tool.Name() == "Glob" || tool.Name() == "Grep" {
			continue
		}
		seenTool[tool.Name()] = true
		toolSummary = append(toolSummary, map[string]any{"key": tool.Name(), "system": true, "enabled": true, "kind": "builtin", "agents": []string{"worker"}, "description": tool.Description()})
	}
	mcpSummary := make([]map[string]any, 0, len(mcps))
	for _, server := range mcps {
		toolNames := append([]string(nil), server.Tools...)
		if toolNames == nil {
			toolNames = []string{}
		}
		mcpSummary = append(mcpSummary, map[string]any{"id": server.ID, "name": server.Name, "enabled": server.Enabled, "transport": server.Transport, "tools": toolNames})
	}
	worker, _ := pg.GetAgentByKey("worker")
	visibleSkills := map[string]bool{}
	if worker != nil {
		if names, err := pg.AgentSkillNames(worker.ID); err == nil {
			for _, name := range names {
				visibleSkills[name] = true
			}
		}
	}
	skillSummary := make([]map[string]any, 0)
	for _, item := range registry.List() {
		if item.Dir == "" {
			continue
		}
		name := filepath.Base(item.Dir)
		if !visibleSkills[name] {
			continue
		}
		skillSummary = append(skillSummary, map[string]any{"name": name, "description": item.Description, "mcps": item.MCPs})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents, "tools": toolSummary, "mcp": mcpSummary, "skills": skillSummary})
}
