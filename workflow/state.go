package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// TaskSnapshot freezes the chosen definition and validated inputs at task
// creation. Updating the reusable definition cannot mutate this value.
type TaskSnapshot struct {
	Definition Definition     `json:"definition"`
	Inputs     map[string]any `json:"inputs"`
	PolicyMode string         `json:"policy_mode,omitempty"`
}

func NewTaskSnapshot(def Definition, inputs map[string]any) (TaskSnapshot, error) {
	if errs := Validate(def); len(errs) != 0 {
		return TaskSnapshot{}, errs
	}
	validated, err := ValidateInputs(def.Inputs, inputs)
	if err != nil {
		return TaskSnapshot{}, err
	}
	return TaskSnapshot{Definition: def, Inputs: validated}, nil
}

func (s TaskSnapshot) EffectivePolicy() Policy {
	policy := s.Definition.Policy
	if s.PolicyMode != "" {
		policy.Mode = s.PolicyMode
	}
	return policy
}

func (s TaskSnapshot) AllowsAdditionalIntents() bool {
	policy := s.EffectivePolicy()
	if s.PolicyMode == "adaptive" && policy.AllowAdditionalIntents == nil {
		return true
	}
	return policy.AllowsAdditional()
}

type FactObservation struct {
	ID       int64
	Source   string
	Summary  string
	Evidence string
	Verified bool
}

type ToolObservation struct {
	RecordID int64  `json:"record_id"`
	Name     string `json:"name"`
	Success  bool   `json:"success"`
}

type IntentObservation struct {
	ID    string
	State string
}

type ArtifactObservation struct {
	Exists   bool
	Produced bool
	Valid    bool
	Path     string
	Values   any
	Message  string
}

type ArtifactReceiptObservation struct {
	IntentID string
	Path     string
	SHA256   string
	Size     int64
}

type CoverageObservation struct {
	RecordID int64  `json:"record_id"`
	Surface  string `json:"surface"`
	RiskArea string `json:"risk_area"`
	Outcome  string `json:"outcome"`
	Evidence string `json:"evidence,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type WaiverObservation struct {
	Actor  string `json:"actor"`
	Reason string `json:"reason"`
}

// Observation contains read-only facts collected from ARTEX's authoritative
// task graph, activity, workspace, skill ledger, coverage ledger, and operator
// interaction records. The evaluator itself never reads models or executes work.
type Observation struct {
	TotalIntents     int
	GoalMet          map[string]bool
	Intents          map[string][]IntentObservation
	Tools            map[string][]ToolObservation
	Skills           map[string]map[string]bool
	Agents           map[string]map[string]bool
	Facts            map[string][]FactObservation
	Artifacts        map[string]map[string]ArtifactObservation
	ArtifactReceipts map[string]map[string]map[string]ArtifactReceiptObservation
	Coverage         map[string][]CoverageObservation
	Approvals        map[string]map[string]bool
	Waivers          map[string]WaiverObservation
	Inputs           map[string]any
	TaskValues       map[string]any
}

type ObjectiveState struct {
	ID              string                `json:"id"`
	Name            string                `json:"name"`
	Required        bool                  `json:"required"`
	Status          string                `json:"status"`
	BlockedBy       []string              `json:"blocked_by,omitempty"`
	Missing         []string              `json:"missing,omitempty"`
	IntentIDs       []string              `json:"intent_ids,omitempty"`
	Tools           []ToolObservation     `json:"tool_executions,omitempty"`
	Evidence        []EvidenceSummary     `json:"evidence,omitempty"`
	Artifacts       []ArtifactSummary     `json:"artifacts,omitempty"`
	CoverageRecords []CoverageObservation `json:"coverage_records,omitempty"`
	Waiver          *WaiverObservation    `json:"waiver,omitempty"`
}

type EvidenceSummary struct {
	ID       int64  `json:"id"`
	Summary  string `json:"summary"`
	Source   string `json:"source"`
	Verified bool   `json:"verified"`
}

type ArtifactSummary struct {
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Exists   bool   `json:"exists"`
	Produced bool   `json:"produced"`
	Valid    bool   `json:"valid"`
	Message  string `json:"message,omitempty"`
}

type State struct {
	WorkflowID string           `json:"workflow_id"`
	Name       string           `json:"name"`
	Version    string           `json:"version"`
	Mode       string           `json:"mode"`
	Satisfied  bool             `json:"satisfied"`
	Objectives []ObjectiveState `json:"objectives"`
}

// IsOptionalGoalPayload identifies the server-created graph goal associated
// with an optional workflow objective. Ordinary task goals remain required.
func IsOptionalGoalPayload(raw []byte) bool {
	var payload struct {
		WorkflowID  string `json:"workflow_id"`
		Version     string `json:"workflow_version"`
		ObjectiveID string `json:"workflow_objective_id"`
		Required    *bool  `json:"workflow_required"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.WorkflowID == "" || payload.Version == "" || payload.ObjectiveID == "" || payload.Required == nil {
		return false
	}
	return !*payload.Required
}

// Evaluate derives objective state from the immutable snapshot and trusted
// application observations. It has no side effects and never dispatches work.
func Evaluate(snapshot TaskSnapshot, observed Observation) State {
	def := snapshot.Definition
	if observed.Inputs == nil {
		observed.Inputs = snapshot.Inputs
	}
	out := State{WorkflowID: def.ID, Name: def.Name, Version: def.Version, Mode: snapshot.EffectivePolicy().Mode, Objectives: make([]ObjectiveState, 0, len(def.Objectives))}
	byID := make(map[string]ObjectiveState, len(def.Objectives))
	for _, o := range topologicalObjectives(def.Objectives) {
		state := ObjectiveState{ID: o.ID, Name: o.Name, Required: o.IsRequired(), Status: "pending"}
		state.Tools = append([]ToolObservation(nil), observed.Tools[o.ID]...)
		for _, fact := range observed.Facts[o.ID] {
			state.Evidence = append(state.Evidence, EvidenceSummary{ID: fact.ID, Summary: fact.Summary, Source: fact.Source, Verified: fact.Verified})
		}
		state.CoverageRecords = append([]CoverageObservation(nil), observed.Coverage[o.ID]...)
		outputNames := make([]string, 0, len(o.Outputs))
		for name := range o.Outputs {
			outputNames = append(outputNames, name)
		}
		sort.Strings(outputNames)
		for _, name := range outputNames {
			artifact := observed.Artifacts[o.ID][name]
			state.Artifacts = append(state.Artifacts, ArtifactSummary{Name: name, Path: artifact.Path, Exists: artifact.Exists, Produced: artifact.Produced, Valid: artifact.Valid, Message: artifact.Message})
		}
		if waiver, ok := observed.Waivers[o.ID]; ok && strings.TrimSpace(waiver.Actor) != "" && strings.TrimSpace(waiver.Reason) != "" {
			state.Status = "waived"
			waiverCopy := waiver
			state.Waiver = &waiverCopy
			byID[o.ID] = state
			continue
		}
		if w := o.When; w != nil {
			ok, missing := evaluatePredicate(*w, o.ID, observed)
			if len(missing) > 0 {
				state.Status = "blocked"
				state.Missing = append(state.Missing, missing...)
			} else if !ok {
				state.Status = "not_applicable"
				byID[o.ID] = state
				continue
			}
		}
		for _, dep := range o.DependsOn {
			depState, exists := byID[dep]
			if !exists || (depState.Status != "satisfied" && depState.Status != "not_applicable" && depState.Status != "waived") {
				state.BlockedBy = append(state.BlockedBy, dep)
			}
		}
		if len(state.BlockedBy) > 0 {
			state.Status = "blocked"
		} else {
			for _, intent := range observed.Intents[o.ID] {
				if intent.ID != "" {
					state.IntentIDs = append(state.IntentIDs, intent.ID)
				}
			}
			if missing := objectiveMissing(o, observed); len(missing) > 0 {
				state.Missing = append(state.Missing, missing...)
				if hasRunning(observed.Intents[o.ID]) {
					state.Status = "in_progress"
				} else if hasFailure(observed.Intents[o.ID]) {
					state.Status = "failed"
				} else if hasCancelled(observed.Intents[o.ID]) {
					state.Status = "cancelled"
				} else {
					state.Status = "eligible"
				}
			} else if !o.IsRequired() {
				state.Status = "eligible"
			} else {
				state.Status = "eligible"
			}
			if observed.GoalMet[o.ID] && len(state.Missing) == 0 {
				state.Status = "satisfied"
			}
		}
		byID[o.ID] = state
	}
	for _, o := range def.Objectives {
		if state, ok := byID[o.ID]; ok {
			out.Objectives = append(out.Objectives, state)
		}
	}
	out.Satisfied = true
	for _, state := range out.Objectives {
		if state.Required && state.Status != "satisfied" && state.Status != "not_applicable" && state.Status != "waived" {
			out.Satisfied = false
			break
		}
	}
	return out
}

func topologicalObjectives(items []Objective) []Objective {
	byID := make(map[string]Objective, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	seen := make(map[string]bool, len(items))
	ordered := make([]Objective, 0, len(items))
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		item, ok := byID[id]
		if !ok {
			return
		}
		for _, dep := range item.DependsOn {
			visit(dep)
		}
		ordered = append(ordered, item)
	}
	for _, item := range items {
		visit(item.ID)
	}
	return ordered
}

func objectiveMissing(o Objective, observed Observation) []string {
	var missing []string
	for _, name := range o.Capabilities.RequiredTools {
		if !hasTool(observed.Tools[o.ID], name) {
			missing = append(missing, "required tool execution: "+name)
		}
	}
	for _, name := range o.Capabilities.RequiredSkills {
		if !observed.Skills[o.ID][name] {
			missing = append(missing, "required skill use: "+name)
		}
	}
	for _, name := range o.Capabilities.RequiredAgents {
		if !observed.Agents[o.ID][name] {
			missing = append(missing, "required agent review: "+name)
		}
	}
	outputNames := make([]string, 0, len(o.Outputs))
	for name := range o.Outputs {
		outputNames = append(outputNames, name)
	}
	sort.Strings(outputNames)
	for _, name := range outputNames {
		artifact := observed.Artifacts[o.ID][name]
		if !artifact.Exists {
			missing = append(missing, "required artifact: "+name)
		} else if !artifact.Produced {
			missing = append(missing, "artifact lacks a trusted worker output receipt: "+name)
		} else if !artifact.Valid {
			reason := artifact.Message
			if reason == "" {
				reason = "validation failed"
			}
			missing = append(missing, "invalid artifact "+name+": "+reason)
		}
	}
	if o.Approval != nil && o.Approval.Required {
		decision := o.Approval.Decision
		if decision == "" {
			decision = DefaultOperatorDecision
		}
		if !observed.Approvals[o.ID][decision] {
			missing = append(missing, "operator decision: "+decision)
		}
	}
	if o.Completion != nil {
		ok, why := evaluatePredicate(*o.Completion, o.ID, observed)
		if !ok {
			if len(why) == 0 {
				why = []string{"completion predicate is not satisfied"}
			}
			missing = append(missing, why...)
		}
	}
	return missing
}

func hasTool(items []ToolObservation, name string) bool {
	for _, item := range items {
		if item.Name == name && item.Success {
			return true
		}
	}
	return false
}

func hasRunning(intents []IntentObservation) bool {
	for _, intent := range intents {
		if intent.State == "running" || intent.State == "open" {
			return true
		}
	}
	return false
}

func hasFailure(intents []IntentObservation) bool {
	for _, intent := range intents {
		if intent.State == "failed" || intent.State == "exhausted" || intent.State == "blocked" {
			return true
		}
	}
	return false
}

func hasCancelled(intents []IntentObservation) bool {
	for _, intent := range intents {
		if intent.State == "stopped" {
			return true
		}
	}
	return false
}

func evaluatePredicate(p Predicate, objectiveID string, observed Observation) (bool, []string) {
	missing := func(reason string) (bool, []string) { return false, []string{reason} }
	switch p.Type {
	case "and":
		var reasons []string
		for _, child := range p.Children {
			ok, why := evaluatePredicate(child, objectiveID, observed)
			if !ok {
				reasons = append(reasons, why...)
			}
		}
		return len(reasons) == 0, reasons
	case "or":
		var reasons []string
		for _, child := range p.Children {
			ok, why := evaluatePredicate(child, objectiveID, observed)
			if ok {
				return true, nil
			}
			reasons = append(reasons, why...)
		}
		return false, []string{"no alternative completion predicate was satisfied"}
	case "not":
		if len(p.Children) != 1 {
			return missing("invalid not predicate")
		}
		ok, _ := evaluatePredicate(p.Children[0], objectiveID, observed)
		return !ok, nil
	case "objective_completed":
		if observed.GoalMet[p.ObjectiveID] {
			return true, nil
		}
		return missing("objective not completed: " + p.ObjectiveID)
	case "tool_execution_succeeded":
		if hasTool(observed.Tools[objectiveID], p.Tool) {
			return true, nil
		}
		return missing("required tool execution: " + p.Tool)
	case "review_exists":
		if observed.Agents[objectiveID][p.Tool] {
			return true, nil
		}
		return missing("required review by agent: " + p.Tool)
	case "fact_exists":
		for _, fact := range observed.Facts[objectiveID] {
			if !fact.Verified || (p.Source != "" && fact.Source != p.Source) || (p.Contains != "" && !strings.Contains(strings.ToLower(fact.Summary), strings.ToLower(p.Contains))) {
				continue
			}
			return true, nil
		}
		return missing("required verified fact is missing")
	case "artifact_exists":
		ref, ok := parseReference(p.Artifact)
		if !ok || ref.Kind != "objectives" {
			return missing("invalid artifact reference")
		}
		a := observed.Artifacts[ref.ObjectiveID][ref.OutputName]
		if a.Exists && a.Produced && a.Valid {
			return true, nil
		}
		return missing("required validated artifact is missing: " + ref.ObjectiveID + "." + ref.OutputName)
	case "coverage_record_exists":
		for _, record := range observed.Coverage[objectiveID] {
			if strings.EqualFold(record.Surface, p.Surface) && strings.EqualFold(record.RiskArea, p.RiskArea) && (p.Outcome == "" || record.Outcome == p.Outcome) && strings.TrimSpace(record.Evidence) != "" && strings.TrimSpace(record.Reason) != "" {
				return true, nil
			}
		}
		return missing("coverage record is missing for " + p.Surface + " / " + p.RiskArea)
	case "operator_approved":
		decision := p.Decision
		if decision == "" {
			decision = DefaultOperatorDecision
		}
		if observed.Approvals[objectiveID][decision] {
			return true, nil
		}
		return missing("operator decision is missing: " + decision)
	case "value_equals", "number_compare":
		v, ok := resolvePredicateReference(p.Reference, observed)
		if !ok {
			return missing("value reference is unavailable: " + p.Reference)
		}
		if p.Type == "value_equals" {
			return jsonEqual(v, p.Value), nil
		}
		left, lok := number(v)
		right, rok := number(p.Value)
		if !lok || !rok {
			return missing("numeric comparison requires numeric values")
		}
		switch p.Operator {
		case "gt":
			return left > right, nil
		case "gte":
			return left >= right, nil
		case "lt":
			return left < right, nil
		case "lte":
			return left <= right, nil
		}
	}
	return missing("unsupported completion predicate")
}

func resolvePredicateReference(raw string, observed Observation) (any, bool) {
	r, ok := parseReference(raw)
	if !ok {
		return nil, false
	}
	switch r.Kind {
	case "inputs":
		v, ok := valueAtPath(observed.Inputs, r.PathParts)
		return v, ok
	case "task":
		v, ok := observed.TaskValues[r.Path]
		return v, ok
	case "objectives":
		v, ok := observed.Artifacts[r.ObjectiveID][r.OutputName]
		if !ok || !v.Exists || !v.Valid {
			return nil, false
		}
		return valueAtPath(v.Values, r.PathParts)
	}
	return nil, false
}

// ResolveObjectiveInputs resolves safe scalar references for one eligible
// objective. Artifact handoffs remain references and are retrieved through the
// task-scoped read_workflow_output tool instead of being copied into context.
func ResolveObjectiveInputs(snapshot TaskSnapshot, objectiveID string, observed Observation, taskValues map[string]any) map[string]any {
	var objective *Objective
	for i := range snapshot.Definition.Objectives {
		if snapshot.Definition.Objectives[i].ID == objectiveID {
			objective = &snapshot.Definition.Objectives[i]
			break
		}
	}
	if objective == nil || len(objective.Inputs) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(objective.Inputs))
	for name, raw := range objective.Inputs {
		ref, ok := parseReference(raw)
		if !ok {
			continue
		}
		switch ref.Kind {
		case "inputs":
			value, exists := valueAtPath(observed.Inputs, ref.PathParts)
			if !exists {
				out[name] = map[string]any{"available": false, "reference": raw}
			} else if inputPathSecret(snapshot.Definition.Inputs, ref.PathParts) {
				out[name] = map[string]any{"available": true, "reference": raw, "value": "[REDACTED]"}
			} else {
				out[name] = map[string]any{"available": true, "reference": raw, "value": value}
			}
		case "task":
			value, exists := taskValues[ref.Path]
			out[name] = map[string]any{"available": exists, "reference": raw, "value": value}
		case "objectives":
			artifact, exists := observed.Artifacts[ref.ObjectiveID][ref.OutputName]
			if !exists || !artifact.Exists || !artifact.Produced || !artifact.Valid {
				out[name] = map[string]any{"available": false, "reference": raw}
			} else {
				out[name] = map[string]any{"available": true, "reference": raw, "artifact": artifact.Path, "objective_id": ref.ObjectiveID, "output": ref.OutputName, "json_pointer": jsonPointer(ref.PathParts)}
			}
		}
	}
	return out
}

func inputPathSecret(schema *ValueSchema, parts []string) bool {
	current := schema
	for _, part := range parts {
		if current == nil || current.Type != "object" {
			return false
		}
		child, ok := current.Properties[part]
		if !ok {
			return false
		}
		if child.Secret {
			return true
		}
		current = &child
	}
	return false
}

func valueAtPath(value any, parts []string) (any, bool) {
	for _, part := range parts {
		switch current := value.(type) {
		case map[string]any:
			next, ok := current[part]
			if !ok {
				return nil, false
			}
			value = next
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(current) {
				return nil, false
			}
			value = current[index]
		default:
			return nil, false
		}
	}
	return value, true
}

func jsonPointer(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	var escaped []string
	for _, part := range parts {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~", "~0"), "/", "~1")
		escaped = append(escaped, part)
	}
	return "/" + strings.Join(escaped, "/")
}

func jsonEqual(a, b any) bool {
	left, err1 := json.Marshal(a)
	right, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(left, right)
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case float32:
		return float64(v), !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

// ValidateStructured checks one bounded JSON artifact against the supported
// schema subset. The caller has already confined the file to the owning task's
// per-intent run directory and capped its size.
func ValidateStructured(schema *ValueSchema, raw []byte) (any, error) {
	if schema == nil {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("invalid JSON: trailing data")
	}
	validated, err := validateValue(*schema, value, "artifact", 0, false)
	if err != nil {
		return nil, err
	}
	return validated, nil
}
