package db

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/workflow"
)

var (
	ErrWorkflowInvalid       = errors.New("invalid workflow definition")
	ErrWorkflowConflict      = errors.New("workflow identifier or name already exists")
	ErrWorkflowPublished     = errors.New("published workflow must be disabled before editing or cloned into a draft")
	ErrWorkflowNotFound      = errors.New("workflow not found")
	ErrWorkflowDisabled      = errors.New("workflow is disabled")
	ErrWorkflowSnapshot      = errors.New("invalid task workflow snapshot")
	ErrWorkflowWaiverInvalid = errors.New("invalid workflow waiver")
	ErrWorkflowWaiverNotOpen = errors.New("workflow objective is not open for waiver")
	ErrWorkflowWaiverExists  = errors.New("workflow objective already has an operator waiver")
)

type WorkflowDefinition struct {
	ID          int64               `json:"id"`
	WorkflowID  string              `json:"workflow_id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Definition  workflow.Definition `json:"definition"`
	CreatedAt   time.Time           `json:"created_at"`
	UpdatedAt   time.Time           `json:"updated_at"`
}

func scanWorkflowDefinition(row interface{ Scan(...any) error }) (*WorkflowDefinition, error) {
	var out WorkflowDefinition
	var raw []byte
	if err := row.Scan(&out.ID, &out.WorkflowID, &out.Name, &out.Description, &raw, &out.CreatedAt, &out.UpdatedAt); err != nil {
		return nil, err
	}
	def, err := workflow.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("stored workflow %q is invalid: %w", out.WorkflowID, err)
	}
	out.Definition = def
	return &out, nil
}

const workflowDefinitionCols = `id, workflow_id, name, description, workflow_definition, created_at, updated_at`

func normalizeWorkflowDefinition(def workflow.Definition) (workflow.Definition, string, string, []byte, error) {
	if errs := workflow.Validate(def); len(errs) != 0 {
		return def, "", "", nil, fmt.Errorf("%w: %v", ErrWorkflowInvalid, errs)
	}
	def.Name = taskTemplateName(def.Name)
	def.Description = strings.TrimSpace(def.Description)
	if def.Name == "" || len([]rune(def.Name)) > MaxTaskTemplateNameRunes {
		return def, "", "", nil, fmt.Errorf("%w: name must be at most %d characters", ErrWorkflowInvalid, MaxTaskTemplateNameRunes)
	}
	if def.Description == "" || len([]rune(def.Description)) > MaxTaskTemplateTextRunes {
		return def, "", "", nil, fmt.Errorf("%w: description must be at most %d characters", ErrWorkflowInvalid, MaxTaskTemplateTextRunes)
	}
	raw, err := workflow.MarshalJSON(def)
	if err != nil {
		return def, "", "", nil, fmt.Errorf("%w: %v", ErrWorkflowInvalid, err)
	}
	return def, taskTemplateNKey(def.Name), def.Goal, raw, nil
}

func (d *DB) CreateWorkflowDefinition(def workflow.Definition) (*WorkflowDefinition, error) {
	def, nkey, goal, raw, err := normalizeWorkflowDefinition(def)
	if err != nil {
		return nil, err
	}
	if goal == "" {
		goal = "Complete the " + def.Name + " methodology."
	}
	out, err := scanWorkflowDefinition(d.QueryRow(`
INSERT INTO task_templates(name, nkey, description, goal, kind, workflow_id, workflow_definition)
VALUES ($1,$2,$3,$4,'workflow',$5,$6)
ON CONFLICT DO NOTHING
RETURNING `+workflowDefinitionCols, def.Name, nkey, def.Description, goal, def.ID, raw))
	if err == sql.ErrNoRows {
		return nil, ErrWorkflowConflict
	}
	if err != nil {
		if taskTemplateUniqueViolation(err) {
			return nil, ErrWorkflowConflict
		}
		return nil, err
	}
	return out, nil
}

func (d *DB) ListWorkflowDefinitions() ([]*WorkflowDefinition, error) {
	rows, err := d.Query(`SELECT ` + workflowDefinitionCols + ` FROM task_templates WHERE kind='workflow' ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WorkflowDefinition{}
	for rows.Next() {
		item, err := scanWorkflowDefinition(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (d *DB) GetWorkflowDefinition(id int64) (*WorkflowDefinition, error) {
	item, err := scanWorkflowDefinition(d.QueryRow(`SELECT `+workflowDefinitionCols+` FROM task_templates WHERE id=$1 AND kind='workflow'`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return item, err
}

func (d *DB) GetWorkflowDefinitionByKey(key string) (*WorkflowDefinition, error) {
	item, err := scanWorkflowDefinition(d.QueryRow(`SELECT `+workflowDefinitionCols+` FROM task_templates WHERE workflow_id=$1 AND kind='workflow'`, key))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return item, err
}

func (d *DB) UpdateWorkflowDefinition(id int64, def workflow.Definition) (*WorkflowDefinition, error) {
	existing, err := d.GetWorkflowDefinition(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, ErrWorkflowNotFound
	}
	if existing.WorkflowID != def.ID {
		return nil, fmt.Errorf("%w: workflow id is immutable; clone the definition to change it", ErrWorkflowInvalid)
	}
	def, nkey, goal, raw, err := normalizeWorkflowDefinition(def)
	if err != nil {
		return nil, err
	}
	if goal == "" {
		goal = "Complete the " + def.Name + " methodology."
	}
	item, err := scanWorkflowDefinition(d.QueryRow(`
UPDATE task_templates
SET name=$2, nkey=$3, description=$4, goal=$5, workflow_definition=$6
WHERE id=$1 AND kind='workflow'
RETURNING `+workflowDefinitionCols, id, def.Name, nkey, def.Description, goal, raw))
	if err == sql.ErrNoRows {
		return nil, ErrWorkflowNotFound
	}
	if err != nil {
		if taskTemplateUniqueViolation(err) {
			return nil, ErrWorkflowConflict
		}
		return nil, err
	}
	return item, nil
}

func (d *DB) DeleteWorkflowDefinition(id int64) (bool, error) {
	result, err := d.Exec(`DELETE FROM task_templates WHERE id=$1 AND kind='workflow'`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (d *DB) WorkflowTaskIDs(definitionID int64) ([]int64, error) {
	rows, err := d.Query(`SELECT task_id FROM task_workflows WHERE definition_id=$1 ORDER BY task_id DESC`, definitionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (d *DB) GetTaskWorkflowSnapshot(taskID int64) (*workflow.TaskSnapshot, int64, error) {
	var raw []byte
	var encrypted string
	var definitionID sql.NullInt64
	err := d.QueryRow(`SELECT snapshot, COALESCE(secret_inputs,''), definition_id FROM task_workflows WHERE task_id=$1`, taskID).Scan(&raw, &encrypted, &definitionID)
	if err == sql.ErrNoRows {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var snapshot workflow.TaskSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, 0, fmt.Errorf("decode workflow snapshot: %w", err)
	}
	if encrypted != "" {
		plain, err := openSecret(colWorkflowInputs, encrypted)
		if err != nil {
			return nil, 0, fmt.Errorf("decrypt workflow inputs: %w", err)
		}
		var secrets map[string]any
		if err := json.Unmarshal([]byte(plain), &secrets); err != nil {
			return nil, 0, fmt.Errorf("decode workflow inputs: %w", err)
		}
		snapshot = workflow.MergeTaskSnapshot(snapshot, secrets)
	}
	if errs := workflow.Validate(snapshot.Definition); len(errs) != 0 {
		return nil, 0, fmt.Errorf("stored workflow snapshot is invalid: %w", errs)
	}
	if snapshot.PolicyMode != "" && snapshot.PolicyMode != "adaptive" && snapshot.PolicyMode != "strict" {
		return nil, 0, fmt.Errorf("stored workflow policy override is invalid")
	}
	if _, err := workflow.ValidateInputs(snapshot.Definition.Inputs, snapshot.Inputs); err != nil {
		return nil, 0, fmt.Errorf("stored workflow inputs are invalid: %w", err)
	}
	var defID int64
	if definitionID.Valid {
		defID = definitionID.Int64
	}
	return &snapshot, defID, nil
}

func insertTaskWorkflow(tx *sql.Tx, taskID, definitionID, explorationID, originFactID int64, snapshot workflow.TaskSnapshot) error {
	if !snapshot.Definition.Enabled {
		return ErrWorkflowDisabled
	}
	if errs := workflow.Validate(snapshot.Definition); len(errs) != 0 {
		return fmt.Errorf("%w: %v", ErrWorkflowSnapshot, errs)
	}
	if snapshot.PolicyMode != "" && snapshot.PolicyMode != "adaptive" && snapshot.PolicyMode != "strict" {
		return fmt.Errorf("%w: invalid policy override", ErrWorkflowSnapshot)
	}
	if _, err := workflow.ValidateInputs(snapshot.Definition.Inputs, snapshot.Inputs); err != nil {
		return fmt.Errorf("%w: %v", ErrWorkflowSnapshot, err)
	}
	public, secrets := workflow.SplitTaskSnapshot(snapshot)
	publicRaw, err := json.Marshal(public)
	if err != nil {
		return err
	}
	secretRaw := ""
	if len(secrets) > 0 {
		secretBytes, err := json.Marshal(secrets)
		if err != nil {
			return err
		}
		secretRaw, err = sealSecret(colWorkflowInputs, string(secretBytes))
		if err != nil {
			return err
		}
	}
	var defID any
	if definitionID > 0 {
		var stored []byte
		if err := tx.QueryRow(`SELECT workflow_definition FROM task_templates WHERE id=$1 AND kind='workflow' FOR SHARE`, definitionID).Scan(&stored); err != nil {
			if err == sql.ErrNoRows {
				return ErrWorkflowNotFound
			}
			return err
		}
		storedDef, err := workflow.Parse(stored)
		if err != nil {
			return fmt.Errorf("stored workflow definition is invalid: %w", err)
		}
		current, err := workflow.MarshalJSON(storedDef)
		if err != nil {
			return err
		}
		candidate, err := workflow.MarshalJSON(snapshot.Definition)
		if err != nil {
			return err
		}
		if string(current) != string(candidate) {
			return fmt.Errorf("%w: selected definition changed; reload it and retry", ErrWorkflowSnapshot)
		}
		if !storedDef.Enabled {
			return ErrWorkflowDisabled
		}
		defID = definitionID
	}
	if _, err := tx.Exec(`INSERT INTO task_workflows(task_id, definition_id, snapshot, secret_inputs) VALUES ($1,$2,$3,$4)`, taskID, defID, publicRaw, secretRaw); err != nil {
		return err
	}
	state := workflow.Evaluate(snapshot, workflow.Observation{Inputs: snapshot.Inputs})
	objectives := make(map[string]workflow.Objective, len(snapshot.Definition.Objectives))
	for _, objective := range snapshot.Definition.Objectives {
		objectives[objective.ID] = objective
	}
	for _, status := range state.Objectives {
		if status.Status == "not_applicable" {
			continue
		}
		objective := objectives[status.ID]
		text := strings.TrimSpace(objective.Name)
		if objective.Description != "" {
			text += ": " + strings.TrimSpace(objective.Description)
		}
		if !status.Required {
			text = "Optional workflow objective: " + text
		}
		payload, err := json.Marshal(map[string]any{
			"text": text, "summary": objective.Name, "description": objective.Description,
			"workflow_id": snapshot.Definition.ID, "workflow_version": snapshot.Definition.Version,
			"workflow_objective_id": objective.ID, "workflow_required": status.Required,
		})
		if err != nil {
			return err
		}
		var goalID int64
		if err := tx.QueryRow(`INSERT INTO exploration_nodes(exploration_id, kind, payload, priority, state, origin)
VALUES ($1,'goal',$2,0,'open','workflow') RETURNING id`, explorationID, string(payload)).Scan(&goalID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO exploration_edges(exploration_id, src_id, rel, dst_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, explorationID, originFactID, RelSpawns, goalID); err != nil {
			return err
		}
	}
	return nil
}

type workflowAnnotation struct {
	WorkflowID  string `json:"workflow_id"`
	Version     string `json:"workflow_version"`
	ObjectiveID string `json:"workflow_objective_id"`
}

// WorkflowObservations reads only task-local records and returns the evidence
// dimensions used by the pure workflow evaluator. It never schedules work.
func (s *ExplorationStore) WorkflowObservations(taskID int64, snapshot workflow.TaskSnapshot) (workflow.Observation, error) {
	obs := workflow.Observation{
		GoalMet: map[string]bool{}, Intents: map[string][]workflow.IntentObservation{},
		Tools: map[string][]workflow.ToolObservation{}, Skills: map[string]map[string]bool{},
		Agents: map[string]map[string]bool{}, Facts: map[string][]workflow.FactObservation{},
		Artifacts:        map[string]map[string]workflow.ArtifactObservation{},
		ArtifactReceipts: map[string]map[string]map[string]workflow.ArtifactReceiptObservation{},
		Coverage:         map[string][]workflow.CoverageObservation{}, Approvals: map[string]map[string]bool{}, Waivers: map[string]workflow.WaiverObservation{},
		Inputs: snapshot.Inputs,
	}
	objectiveIDs := make(map[string]bool, len(snapshot.Definition.Objectives))
	declaredOutputs := make(map[string]map[string]workflow.Output, len(snapshot.Definition.Objectives))
	for _, objective := range snapshot.Definition.Objectives {
		objectiveIDs[objective.ID] = true
		declaredOutputs[objective.ID] = objective.Outputs
	}
	validAnnotation := func(raw []byte) (string, bool) {
		var meta workflowAnnotation
		if json.Unmarshal(raw, &meta) != nil || meta.WorkflowID != snapshot.Definition.ID || meta.Version != snapshot.Definition.Version || !objectiveIDs[meta.ObjectiveID] {
			return "", false
		}
		return meta.ObjectiveID, true
	}
	rows, err := s.db.Query(`SELECT payload, state FROM exploration_nodes WHERE exploration_id=$1 AND kind='goal'`, s.expID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var raw []byte
		var state string
		if err := rows.Scan(&raw, &state); err != nil {
			rows.Close()
			return obs, err
		}
		if objectiveID, ok := validAnnotation(raw); ok && state == "met" {
			obs.GoalMet[objectiveID] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT worker, metadata FROM activity WHERE exploration_id=$1 AND kind='workflow_waiver' ORDER BY id`, s.expID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var worker string
		var raw []byte
		if err := rows.Scan(&worker, &raw); err != nil {
			rows.Close()
			return obs, err
		}
		var waiver struct {
			WorkflowID  string `json:"workflow_id"`
			Version     string `json:"workflow_version"`
			ObjectiveID string `json:"objective_id"`
			Actor       string `json:"actor"`
			Reason      string `json:"reason"`
		}
		if json.Unmarshal(raw, &waiver) != nil || worker != "operator" || waiver.WorkflowID != snapshot.Definition.ID || waiver.Version != snapshot.Definition.Version || !objectiveIDs[waiver.ObjectiveID] || strings.TrimSpace(waiver.Actor) == "" || strings.TrimSpace(waiver.Reason) == "" {
			continue
		}
		obs.Waivers[waiver.ObjectiveID] = workflow.WaiverObservation{Actor: waiver.Actor, Reason: waiver.Reason}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	intentObjectives := map[int64]string{}
	rows, err = s.db.Query(`SELECT id, payload, state FROM exploration_nodes WHERE exploration_id=$1 AND kind='intent' ORDER BY id`, s.expID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var id int64
		var raw []byte
		var state string
		if err := rows.Scan(&id, &raw, &state); err != nil {
			rows.Close()
			return obs, err
		}
		obs.TotalIntents++
		if objectiveID, ok := validAnnotation(raw); ok {
			intentObjectives[id] = objectiveID
			obs.Intents[objectiveID] = append(obs.Intents[objectiveID], workflow.IntentObservation{ID: strconv.FormatInt(id, 10), State: state})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT a.node_id, n.payload, a.worker, a.metadata FROM activity a
JOIN exploration_nodes n ON n.id=a.node_id AND n.exploration_id=a.exploration_id AND n.kind='intent'
WHERE a.exploration_id=$1 AND a.kind='workflow_artifact' AND a.node_id IS NOT NULL
ORDER BY a.id`, s.expID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var intentID int64
		var intentRaw, raw []byte
		var worker string
		if err := rows.Scan(&intentID, &intentRaw, &worker, &raw); err != nil {
			rows.Close()
			return obs, err
		}
		objectiveID, ok := validAnnotation(intentRaw)
		if !ok || intentObjectives[intentID] != objectiveID || !(strings.HasPrefix(worker, "work#") || worker == "chat") {
			continue
		}
		var receipt struct {
			WorkflowID  string `json:"workflow_id"`
			Version     string `json:"workflow_version"`
			ObjectiveID string `json:"objective_id"`
			Output      string `json:"output"`
			Path        string `json:"path"`
			SHA256      string `json:"sha256"`
			Size        int64  `json:"size"`
		}
		if json.Unmarshal(raw, &receipt) != nil || receipt.WorkflowID != snapshot.Definition.ID || receipt.Version != snapshot.Definition.Version || receipt.ObjectiveID != objectiveID || receipt.Size < 0 {
			continue
		}
		output, exists := declaredOutputs[objectiveID][receipt.Output]
		if !exists || output.Artifact != receipt.Path {
			continue
		}
		digest, err := hex.DecodeString(receipt.SHA256)
		if err != nil || len(digest) != 32 {
			continue
		}
		if obs.ArtifactReceipts[objectiveID] == nil {
			obs.ArtifactReceipts[objectiveID] = map[string]map[string]workflow.ArtifactReceiptObservation{}
		}
		if obs.ArtifactReceipts[objectiveID][receipt.Output] == nil {
			obs.ArtifactReceipts[objectiveID][receipt.Output] = map[string]workflow.ArtifactReceiptObservation{}
		}
		intentKey := strconv.FormatInt(intentID, 10)
		obs.ArtifactReceipts[objectiveID][receipt.Output][intentKey] = workflow.ArtifactReceiptObservation{
			IntentID: intentKey, Path: receipt.Path, SHA256: strings.ToLower(receipt.SHA256), Size: receipt.Size,
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT a.id, n.payload, a.tool, a.is_error FROM activity a
JOIN exploration_nodes n ON n.id=a.node_id AND n.exploration_id=a.exploration_id
WHERE a.exploration_id=$1 AND a.kind='tool_result' AND a.tool<>'' AND n.kind='intent'
ORDER BY a.id`, s.expID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var recordID int64
		var raw []byte
		var name string
		var isError bool
		if err := rows.Scan(&recordID, &raw, &name, &isError); err != nil {
			rows.Close()
			return obs, err
		}
		if objectiveID, ok := validAnnotation(raw); ok {
			obs.Tools[objectiveID] = append(obs.Tools[objectiveID], workflow.ToolObservation{RecordID: recordID, Name: name, Success: !isError})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT i.payload, f.payload, f.id FROM exploration_edges e
JOIN exploration_nodes i ON i.id=e.src_id AND i.exploration_id=e.exploration_id AND i.kind='intent'
JOIN exploration_nodes f ON f.id=e.dst_id AND f.exploration_id=e.exploration_id AND f.kind='fact'
WHERE e.exploration_id=$1 AND e.rel=$2 ORDER BY f.id`, s.expID, RelYields)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var intentRaw, factRaw []byte
		var factID int64
		if err := rows.Scan(&intentRaw, &factRaw, &factID); err != nil {
			rows.Close()
			return obs, err
		}
		objectiveID, ok := validAnnotation(intentRaw)
		if !ok {
			continue
		}
		fact, err := workflowFactObservation(s, factRaw)
		if err != nil {
			rows.Close()
			return obs, err
		}
		fact.ID = factID
		obs.Facts[objectiveID] = append(obs.Facts[objectiveID], fact)
		if fact.Source == "operator_input" && fact.Verified {
			for _, objective := range snapshot.Definition.Objectives {
				if objective.ID != objectiveID || objective.Approval == nil || !objective.Approval.Required {
					continue
				}
				decision := objective.Approval.Decision
				if decision == "" {
					decision = workflow.DefaultOperatorDecision
				}
				if equalOperatorText(fact.Summary, decision) && equalOperatorText(fact.Evidence, decision) {
					if obs.Approvals[objectiveID] == nil {
						obs.Approvals[objectiveID] = map[string]bool{}
					}
					obs.Approvals[objectiveID][decision] = true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT intent_id, skill FROM skill_usage
WHERE task_id=$1 AND exploration_id=$2 AND found=true AND intent_id IS NOT NULL`, taskID, s.expID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var intentID int64
		var skill string
		if err := rows.Scan(&intentID, &skill); err != nil {
			rows.Close()
			return obs, err
		}
		if objectiveID, ok := intentObjectives[intentID]; ok {
			if obs.Skills[objectiveID] == nil {
				obs.Skills[objectiveID] = map[string]bool{}
			}
			obs.Skills[objectiveID][skill] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT id, intent_id, surface, risk_area, outcome, evidence, reason FROM coverage_ledger
WHERE task_id=$1 AND intent_id IS NOT NULL ORDER BY risk_area, surface`, taskID)
	if err != nil {
		return obs, err
	}
	for rows.Next() {
		var recordID int64
		var intentID int64
		var record workflow.CoverageObservation
		if err := rows.Scan(&recordID, &intentID, &record.Surface, &record.RiskArea, &record.Outcome, &record.Evidence, &record.Reason); err != nil {
			rows.Close()
			return obs, err
		}
		record.RecordID = recordID
		if objectiveID, ok := intentObjectives[intentID]; ok {
			obs.Coverage[objectiveID] = append(obs.Coverage[objectiveID], record)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return obs, err
	}
	rows.Close()
	return obs, nil
}

func workflowFactObservation(store *ExplorationStore, raw []byte) (workflow.FactObservation, error) {
	var fact struct {
		Summary    string `json:"summary"`
		Source     string `json:"source"`
		Provenance string `json:"provenance"`
		Confidence string `json:"confidence"`
		Evidence   string `json:"evidence"`
		ActivityID int64  `json:"provenance_activity_id"`
	}
	if err := json.Unmarshal(raw, &fact); err != nil {
		return workflow.FactObservation{}, err
	}
	out := workflow.FactObservation{Source: fact.Source, Summary: fact.Summary, Evidence: fact.Evidence}
	if strings.EqualFold(fact.Confidence, "observed") && fact.ActivityID > 0 {
		switch {
		case fact.Source == "tool_output" && fact.Provenance == "recorded_activity":
			if matched, err := store.ActivityMatchesProvenance(fact.ActivityID, false); err != nil {
				return out, err
			} else if matched {
				quoted := factEvidenceLines(fact.Evidence)
				if len(quoted) > 0 {
					out.Verified, err = store.ToolResultContainsQuotedLines(fact.ActivityID, quoted)
					if err != nil {
						return out, err
					}
				}
			}
		case fact.Source == "operator_input" && fact.Provenance == "operator_input":
			if matched, err := store.ActivityMatchesProvenance(fact.ActivityID, true); err != nil {
				return out, err
			} else if matched {
				out.Verified = equalOperatorText(fact.Summary, fact.Evidence)
			}
		}
	}
	return out, nil
}

func factEvidenceLines(evidence string) []string {
	var out []string
	for _, line := range strings.Split(evidence, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func equalOperatorText(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

func (s *ExplorationStore) WaiveWorkflowObjective(workflowID, version, objectiveID, actor, reason string) (Activity, error) {
	var out Activity
	workflowID, version = strings.TrimSpace(workflowID), strings.TrimSpace(version)
	objectiveID, actor, reason = strings.TrimSpace(objectiveID), strings.TrimSpace(actor), strings.TrimSpace(reason)
	if workflowID == "" || version == "" || objectiveID == "" || actor == "" || reason == "" || len(reason) > 2000 {
		return out, fmt.Errorf("%w: workflow id, version, objective, actor, and a reason of 1..2000 characters are required", ErrWorkflowWaiverInvalid)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var goalID int64
	var goalState string
	var payload []byte
	err = tx.QueryRow(`SELECT id, state, payload FROM exploration_nodes
WHERE exploration_id=$1 AND kind='goal' AND payload->>'workflow_id'=$2
  AND payload->>'workflow_version'=$3 AND payload->>'workflow_objective_id'=$4
FOR UPDATE`, s.expID, workflowID, version, objectiveID).Scan(&goalID, &goalState, &payload)
	if err == sql.ErrNoRows {
		return out, fmt.Errorf("%w: objective %q is not an applicable mandatory objective in this task", ErrWorkflowWaiverInvalid, objectiveID)
	}
	if err != nil {
		return out, err
	}
	if goalState != "open" && goalState != "met" {
		return out, ErrWorkflowWaiverNotOpen
	}
	var alreadyWaived bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM activity WHERE exploration_id=$1 AND kind='workflow_waiver'
AND metadata->>'workflow_id'=$2 AND metadata->>'workflow_version'=$3 AND metadata->>'objective_id'=$4)`, s.expID, workflowID, version, objectiveID).Scan(&alreadyWaived); err != nil {
		return out, err
	}
	if alreadyWaived {
		return out, ErrWorkflowWaiverExists
	}
	metadata, err := json.Marshal(map[string]string{
		"workflow_id": workflowID, "workflow_version": version, "objective_id": objectiveID,
		"actor": actor, "reason": reason,
	})
	if err != nil {
		return out, err
	}
	summary := "Operator waived workflow objective " + objectiveID
	if err := tx.QueryRow(`INSERT INTO activity(exploration_id, node_id, worker, kind, is_error, summary, detail, metadata)
VALUES ($1,$2,'operator','workflow_waiver',false,$3,$4,$5) RETURNING id, created_at`, s.expID, goalID, summary, reason, string(metadata)).Scan(&out.ID, &out.CreatedAt); err != nil {
		return out, err
	}
	if _, err := tx.Exec(`UPDATE exploration_nodes SET state='met', blocked_reason=NULL, content_version=content_version+1, updated_at=now()
WHERE id=$1 AND exploration_id=$2 AND kind='goal' AND state IN ('open','met')`, goalID, s.expID); err != nil {
		return out, err
	}
	if err := tx.Commit(); err != nil {
		return out, err
	}
	out.NodeID, out.Worker, out.Kind, out.Summary, out.Detail, out.Metadata = &goalID, "operator", "workflow_waiver", summary, reason, metadata
	return out, nil
}
