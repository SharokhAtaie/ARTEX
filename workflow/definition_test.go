package workflow

import (
	"os"
	"strings"
	"testing"
)

const validDefinition = `api_version: artex/workflow/v1
schema_version: 1
id: review-js
name: JavaScript review
description: Evidence-based review
version: 1.0.0
enabled: true
inputs:
  type: object
  required: [source_directory]
  properties:
    source_directory:
      type: string
    depth:
      type: string
      enum: [standard, comprehensive]
      default: comprehensive
policy:
  mode: adaptive
objectives:
  - id: inventory
    name: Inventory
    required: true
    capabilities:
      required_tools: [javascript-inventory]
    outputs:
      manifest:
        artifact: manifest.json
        schema:
          type: object
          required: [files]
          properties:
            files:
              type: array
              items: {type: string}
  - id: analyze
    name: Analyze
    required: true
    depends_on: [inventory]
    inputs:
      manifest: '${{ objectives.inventory.outputs.manifest }}'
    completion:
      type: and
      children:
        - type: tool_execution_succeeded
          tool: javascript-static-analysis
        - type: artifact_exists
          artifact: '${{ objectives.inventory.outputs.manifest }}'
`

func TestParseAndRoundTripJSONYAML(t *testing.T) {
	d, err := Parse([]byte(validDefinition))
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "review-js" || len(d.Objectives) != 2 || d.Policy.Mode != "adaptive" {
		t.Fatalf("unexpected definition: %+v", d)
	}

	rawJSON, err := MarshalJSON(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(rawJSON); err != nil {
		t.Fatalf("JSON reparse: %v", err)
	}
	rawYAML, err := MarshalYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(rawYAML); err != nil {
		t.Fatalf("YAML reparse: %v", err)
	}
}

func TestParseRejectsUnknownAndOversizedDefinitions(t *testing.T) {
	unknown := strings.Replace(validDefinition, "enabled: true", "enabled: true\nexecute: echo unsafe", 1)
	if _, err := Parse([]byte(unknown)); err == nil || !strings.Contains(err.Error(), "execute") {
		t.Fatalf("unknown field error = %v", err)
	}
	if _, err := Parse(make([]byte, MaxDefinitionBytes+1)); err == nil {
		t.Fatal("oversized definition accepted")
	}
}

func TestValidateRejectsDuplicateMissingAndCircularDependencies(t *testing.T) {
	dup := strings.Replace(validDefinition, "  - id: analyze", "  - id: inventory\n    name: Duplicate\n  - id: analyze", 1)
	if _, err := Parse([]byte(dup)); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate error = %v", err)
	}

	missing := strings.Replace(validDefinition, "depends_on: [inventory]", "depends_on: [missing]", 1)
	if _, err := Parse([]byte(missing)); err == nil || !strings.Contains(err.Error(), `objective "missing" does not exist`) {
		t.Fatalf("missing dependency error = %v", err)
	}

	cycle := strings.Replace(validDefinition, "    required: true\n    capabilities:", "    required: true\n    depends_on: [analyze]\n    capabilities:", 1)
	if _, err := Parse([]byte(cycle)); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle error = %v", err)
	}
}

func TestValidateRejectsIntentLimitBelowMandatoryObjectiveCount(t *testing.T) {
	d, err := Parse([]byte(validDefinition))
	if err != nil {
		t.Fatal(err)
	}
	d.Resources.MaxIntents = 1
	if errs := Validate(d); len(errs) == 0 || !strings.Contains(errs.Error(), "one intent for each") {
		t.Fatalf("undersized intent limit errors = %v", errs)
	}
	d.Resources.MaxIntents = 2
	if errs := Validate(d); len(errs) != 0 {
		t.Fatalf("sufficient intent limit rejected: %v", errs)
	}
}

func TestValidateBoundsSerializedDefinitionSize(t *testing.T) {
	d, err := Parse([]byte(validDefinition))
	if err != nil {
		t.Fatal(err)
	}
	d.Objectives[0].Instructions = strings.Repeat("x", MaxDefinitionBytes)
	if errs := Validate(d); len(errs) == 0 || !strings.Contains(errs.Error(), "serialized definition exceeds") {
		t.Fatalf("oversized definition errors = %v", errs)
	}
}

func TestValidateRejectsInvalidMappingsPredicatesAndArtifactPaths(t *testing.T) {
	badInput := strings.Replace(validDefinition, "${{ objectives.inventory.outputs.manifest }}", "${{ objectives.ghost.outputs.missing }}", 1)
	if _, err := Parse([]byte(badInput)); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("mapping error = %v", err)
	}

	badPredicate := strings.Replace(validDefinition, "type: tool_execution_succeeded", "type: shell_expression", 1)
	if _, err := Parse([]byte(badPredicate)); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("predicate error = %v", err)
	}

	badPath := strings.Replace(validDefinition, "artifact: manifest.json", "artifact: ../manifest.json", 1)
	if _, err := Parse([]byte(badPath)); err == nil || !strings.Contains(err.Error(), "relative file path") {
		t.Fatalf("artifact path error = %v", err)
	}
}

func TestValidateChecksInputSchemaDefaultsAndTypedPredicateValues(t *testing.T) {
	d, err := Parse([]byte(validDefinition))
	if err != nil {
		t.Fatal(err)
	}
	depth := d.Inputs.Properties["depth"]
	depth.Default = 7
	d.Inputs.Properties["depth"] = depth
	if errs := Validate(d); len(errs) == 0 || !strings.Contains(errs.Error(), "inputs.properties.depth.default") {
		t.Fatalf("invalid schema default errors = %v", errs)
	}

	d, err = Parse([]byte(validDefinition))
	if err != nil {
		t.Fatal(err)
	}
	predicate := Predicate{Type: "number_compare", Reference: "${{ inputs.depth }}", Operator: "gte", Value: 2}
	d.Objectives[1].Completion = &predicate
	if errs := Validate(d); len(errs) == 0 || !strings.Contains(errs.Error(), "numeric comparison cannot use a string") {
		t.Fatalf("mismatched predicate type errors = %v", errs)
	}
	predicate.Type, predicate.Operator, predicate.Value = "value_equals", "", nil
	d.Objectives[1].Completion = &predicate
	if errs := Validate(d); len(errs) == 0 || !strings.Contains(errs.Error(), "completion.value") {
		t.Fatalf("missing equality value errors = %v", errs)
	}
}

func TestValidateInputsAppliesDefaultsAndRejectsUnknownValues(t *testing.T) {
	d, err := Parse([]byte(validDefinition))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ValidateInputs(d.Inputs, map[string]any{"source_directory": "/workspace"})
	if err != nil {
		t.Fatal(err)
	}
	if got["depth"] != "comprehensive" {
		t.Fatalf("default depth = %#v", got["depth"])
	}
	if _, err := ValidateInputs(d.Inputs, map[string]any{"source_directory": "x", "unexpected": "y"}); err == nil {
		t.Fatal("undeclared input accepted")
	}
	if _, err := ValidateInputs(d.Inputs, map[string]any{}); err == nil {
		t.Fatal("missing required input accepted")
	}
}

func TestJSReviewWorkflowExampleParses(t *testing.T) {
	raw, err := os.ReadFile("../docs/examples/js-review.workflow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	definition, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse js-review example: %v", err)
	}
	if definition.ID != "js-review" || len(definition.Objectives) != 3 || definition.Policy.Mode != "strict" {
		t.Fatalf("unexpected js-review example: id=%q objectives=%d mode=%q", definition.ID, len(definition.Objectives), definition.Policy.Mode)
	}
}

func TestNestedReferencesResolveAndSecretInputsCannotBeMapped(t *testing.T) {
	def := Definition{
		APIVersion: APIVersion, ID: "nested", Name: "Nested", Description: "fixture", Version: "1.0.0", Enabled: true,
		Inputs: &ValueSchema{Type: "object", Required: []string{"config"}, Properties: map[string]ValueSchema{
			"config": {Type: "object", Required: []string{"region"}, Properties: map[string]ValueSchema{"region": {Type: "string"}}},
		}},
		Policy:     Policy{Mode: "adaptive"},
		Objectives: []Objective{{ID: "consume", Name: "Consume", Inputs: map[string]string{"region": "${{ inputs.config.region }}"}}},
	}
	if errs := Validate(def); len(errs) != 0 {
		t.Fatalf("nested declared reference rejected: %v", errs)
	}
	snapshot, err := NewTaskSnapshot(def, map[string]any{"config": map[string]any{"region": "eu"}})
	if err != nil {
		t.Fatal(err)
	}
	resolved := ResolveObjectiveInputs(snapshot, "consume", Observation{Inputs: snapshot.Inputs}, nil)
	entry := resolved["region"].(map[string]any)
	if entry["value"] != "eu" {
		t.Fatalf("nested input resolved as %+v", entry)
	}

	def.Inputs.Properties["config"] = ValueSchema{Type: "object", Properties: map[string]ValueSchema{"region": {Type: "string", Secret: true}}}
	if errs := Validate(def); len(errs) == 0 || !strings.Contains(errs.Error(), "secret inputs cannot be mapped") {
		t.Fatalf("secret input mapping errors = %v", errs)
	}
}
