package workflow

import "testing"

func boolPtr(v bool) *bool { return &v }

func TestEvaluateRequiresTrustedToolArtifactAndGoalState(t *testing.T) {
	def := Definition{
		APIVersion: APIVersion, ID: "review", Name: "Review", Description: "fixture", Version: "1.0.0", Enabled: true,
		Policy: Policy{Mode: "strict"},
		Objectives: []Objective{{
			ID: "inventory", Name: "Inventory", Required: boolPtr(true),
			Capabilities: Capabilities{RequiredTools: []string{"inventory-tool"}},
			Outputs:      map[string]Output{"manifest": {Artifact: "manifest.json", Schema: &ValueSchema{Type: "object", Required: []string{"files"}, Properties: map[string]ValueSchema{"files": {Type: "array", Items: &ValueSchema{Type: "string"}}}}}},
		}},
	}
	snapshot := TaskSnapshot{Definition: def, Inputs: map[string]any{}}

	base := Observation{GoalMet: map[string]bool{"inventory": true}, Intents: map[string][]IntentObservation{"inventory": {{ID: "17", State: "done"}}}}
	state := Evaluate(snapshot, base)
	if state.Satisfied || state.Objectives[0].Status != "eligible" {
		t.Fatalf("unverified objective state = %+v", state.Objectives[0])
	}

	base.Tools = map[string][]ToolObservation{"inventory": {{Name: "inventory-tool", Success: true}}}
	base.Artifacts = map[string]map[string]ArtifactObservation{"inventory": {"manifest": {Exists: true, Produced: true, Valid: false, Message: "artifact.files must be an array"}}}
	state = Evaluate(snapshot, base)
	if state.Satisfied || state.Objectives[0].Status != "eligible" {
		t.Fatalf("invalid artifact state = %+v", state.Objectives[0])
	}

	base.Artifacts["inventory"]["manifest"] = ArtifactObservation{Exists: true, Produced: true, Valid: true, Path: "tasks/1/i17/manifest.json"}
	state = Evaluate(snapshot, base)
	if !state.Satisfied || state.Objectives[0].Status != "satisfied" {
		t.Fatalf("satisfied state = %+v", state.Objectives[0])
	}

	base.Artifacts["inventory"]["manifest"] = ArtifactObservation{Exists: true, Produced: true, Valid: false, Message: "schema mismatch"}
	state = Evaluate(snapshot, base)
	if state.Satisfied || state.Objectives[0].Status != "eligible" {
		t.Fatalf("evidence invalidation state = %+v", state.Objectives[0])
	}
}

func TestEvaluateOrdersDependenciesAndHonorsApplicability(t *testing.T) {
	def := Definition{APIVersion: APIVersion, ID: "ordered", Name: "Ordered", Description: "fixture", Version: "1.0.0", Enabled: true,
		Inputs: &ValueSchema{Type: "object", Properties: map[string]ValueSchema{"enabled": {Type: "boolean"}}}, Policy: Policy{Mode: "adaptive"},
		Objectives: []Objective{
			{ID: "second", Name: "Second", Required: boolPtr(true), DependsOn: []string{"first"}},
			{ID: "optional", Name: "Optional", Required: boolPtr(false)},
			{ID: "first", Name: "First", Required: boolPtr(true), When: &Predicate{Type: "value_equals", Reference: "${{ inputs.enabled }}", Value: true}},
		},
	}
	snapshot := TaskSnapshot{Definition: def, Inputs: map[string]any{"enabled": false}}
	state := Evaluate(snapshot, Observation{Inputs: snapshot.Inputs, GoalMet: map[string]bool{"second": true}})
	if !state.Satisfied {
		t.Fatalf("not-applicable prerequisite should not block: %+v", state.Objectives)
	}
	if state.Objectives[2].Status != "not_applicable" {
		t.Fatalf("first status = %q", state.Objectives[2].Status)
	}
	if state.Objectives[0].Status != "satisfied" {
		t.Fatalf("second status = %q", state.Objectives[0].Status)
	}
}

func TestOptionalObjectiveIsEligibleButNeverBlocksWorkflowSatisfaction(t *testing.T) {
	def := Definition{
		APIVersion: APIVersion, ID: "optional", Name: "Optional", Description: "fixture", Version: "1.0.0", Enabled: true,
		Policy: Policy{Mode: "strict"},
		Objectives: []Objective{
			{ID: "required", Name: "Required", Required: boolPtr(true)},
			{ID: "extra", Name: "Extra", Required: boolPtr(false)},
		},
	}
	snapshot := TaskSnapshot{Definition: def, Inputs: map[string]any{}}
	state := Evaluate(snapshot, Observation{})
	if state.Satisfied || state.Objectives[1].Status != "eligible" {
		t.Fatalf("optional objective was not eligible: %+v", state)
	}
	state = Evaluate(snapshot, Observation{GoalMet: map[string]bool{"required": true}})
	if !state.Satisfied || state.Objectives[0].Status != "satisfied" || state.Objectives[1].Status != "eligible" {
		t.Fatalf("open optional objective blocked required completion: %+v", state)
	}
}

func TestValidateStructuredEnforcesOutputSchema(t *testing.T) {
	schema := &ValueSchema{Type: "object", Required: []string{"count"}, Properties: map[string]ValueSchema{"count": {Type: "integer", Default: 4}}}
	if _, err := ValidateStructured(schema, []byte(`{"count":4}`)); err != nil {
		t.Fatalf("valid artifact: %v", err)
	}
	if _, err := ValidateStructured(schema, []byte(`{}`)); err == nil {
		t.Fatal("output schema default incorrectly satisfied a missing required field")
	}
	if _, err := ValidateStructured(schema, []byte(`{"count":"4"}`)); err == nil {
		t.Fatal("wrong artifact type accepted")
	}
	if _, err := ValidateStructured(schema, []byte(`{"count":4,"extra":true}`)); err == nil {
		t.Fatal("undeclared artifact field accepted")
	}
}
