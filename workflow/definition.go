// Package workflow contains bounded Workflow definition parsing and evaluation
// primitives. It does not schedule work, generate intents, or execute tools.
package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	APIVersion              = "artex/workflow/v1"
	DefaultOperatorDecision = "approved as requested"
	MaxDefinitionBytes      = 512 << 10
	MaxObjectives           = 128
	MaxIntents              = 1000
	MaxInputDepth           = 8
	MaxPredicateDepth       = 8
)

var (
	workflowIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	versionPattern    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)
	refPattern        = regexp.MustCompile(`^\$\{\{\s*([a-z][a-z0-9_.-]*)\s*\}\}$`)
	refPartPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,120}$`)
)

// Definition is a user-authored methodology. The serialized form is immutable
// once copied into a task snapshot.
type Definition struct {
	APIVersion  string       `json:"api_version" yaml:"api_version"`
	Schema      int          `json:"schema_version,omitempty" yaml:"schema_version,omitempty"`
	ID          string       `json:"id" yaml:"id"`
	Name        string       `json:"name" yaml:"name"`
	Description string       `json:"description" yaml:"description"`
	Goal        string       `json:"goal,omitempty" yaml:"goal,omitempty"`
	Version     string       `json:"version" yaml:"version"`
	Tags        []string     `json:"tags,omitempty" yaml:"tags,omitempty"`
	Category    string       `json:"category,omitempty" yaml:"category,omitempty"`
	Enabled     bool         `json:"enabled" yaml:"enabled"`
	Inputs      *ValueSchema `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	Policy      Policy       `json:"policy" yaml:"policy"`
	Resources   Resources    `json:"resources,omitempty" yaml:"resources,omitempty"`
	Objectives  []Objective  `json:"objectives" yaml:"objectives"`
}

type Policy struct {
	Mode                   string `json:"mode" yaml:"mode"`
	AllowAdditionalIntents *bool  `json:"allow_additional_intents,omitempty" yaml:"allow_additional_intents,omitempty"`
}

func (p Policy) AllowsAdditional() bool {
	if p.AllowAdditionalIntents != nil {
		return *p.AllowAdditionalIntents
	}
	return p.Mode != "strict"
}

// Resources bounds methodology-level growth. ARTEX's existing task and intent
// token/turn budgets remain authoritative for model and execution cost.
type Resources struct {
	MaxIntents       int `json:"max_intents,omitempty" yaml:"max_intents,omitempty"`
	MaxArtifactBytes int `json:"max_artifact_bytes,omitempty" yaml:"max_artifact_bytes,omitempty"`
}

type Objective struct {
	ID           string            `json:"id" yaml:"id"`
	Name         string            `json:"name" yaml:"name"`
	Description  string            `json:"description,omitempty" yaml:"description,omitempty"`
	Instructions string            `json:"instructions,omitempty" yaml:"instructions,omitempty"`
	Required     *bool             `json:"required,omitempty" yaml:"required,omitempty"`
	DependsOn    []string          `json:"depends_on,omitempty" yaml:"depends_on,omitempty"`
	When         *Predicate        `json:"when,omitempty" yaml:"when,omitempty"`
	Capabilities Capabilities      `json:"capabilities,omitempty" yaml:"capabilities,omitempty"`
	Inputs       map[string]string `json:"inputs,omitempty" yaml:"inputs,omitempty"`
	Outputs      map[string]Output `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	Completion   *Predicate        `json:"completion,omitempty" yaml:"completion,omitempty"`
	Failure      string            `json:"failure,omitempty" yaml:"failure,omitempty"`
	Approval     *Approval         `json:"approval,omitempty" yaml:"approval,omitempty"`
}

func (o Objective) IsRequired() bool { return o.Required == nil || *o.Required }

type Capabilities struct {
	Tools          []string `json:"tools,omitempty" yaml:"tools,omitempty"`
	RequiredTools  []string `json:"required_tools,omitempty" yaml:"required_tools,omitempty"`
	Skills         []string `json:"skills,omitempty" yaml:"skills,omitempty"`
	RequiredSkills []string `json:"required_skills,omitempty" yaml:"required_skills,omitempty"`
	Agents         []string `json:"agents,omitempty" yaml:"agents,omitempty"`
	RequiredAgents []string `json:"required_agents,omitempty" yaml:"required_agents,omitempty"`
	MCPServers     []string `json:"mcp_servers,omitempty" yaml:"mcp_servers,omitempty"`
	MCPTools       []string `json:"mcp_tools,omitempty" yaml:"mcp_tools,omitempty"`
}

type Approval struct {
	Required bool   `json:"required" yaml:"required"`
	Question string `json:"question" yaml:"question"`
	Decision string `json:"decision,omitempty" yaml:"decision,omitempty"`
}

type Output struct {
	Artifact string       `json:"artifact" yaml:"artifact"`
	Schema   *ValueSchema `json:"schema,omitempty" yaml:"schema,omitempty"`
}

// ValueSchema is a deliberately small JSON Schema subset. Unsupported keywords
// are rejected by strict decoding rather than being silently ignored.
type ValueSchema struct {
	Type        string                 `json:"type" yaml:"type"`
	Description string                 `json:"description,omitempty" yaml:"description,omitempty"`
	Required    []string               `json:"required,omitempty" yaml:"required,omitempty"`
	Properties  map[string]ValueSchema `json:"properties,omitempty" yaml:"properties,omitempty"`
	Items       *ValueSchema           `json:"items,omitempty" yaml:"items,omitempty"`
	Enum        []any                  `json:"enum,omitempty" yaml:"enum,omitempty"`
	Default     any                    `json:"default,omitempty" yaml:"default,omitempty"`
	Secret      bool                   `json:"secret,omitempty" yaml:"secret,omitempty"`
}

// Predicate is a restricted declarative expression. The evaluator supports
// only these typed forms; definitions cannot contain executable code.
type Predicate struct {
	Type        string      `json:"type" yaml:"type"`
	ObjectiveID string      `json:"objective_id,omitempty" yaml:"objective_id,omitempty"`
	Tool        string      `json:"tool,omitempty" yaml:"tool,omitempty"`
	Source      string      `json:"source,omitempty" yaml:"source,omitempty"`
	Contains    string      `json:"contains,omitempty" yaml:"contains,omitempty"`
	Artifact    string      `json:"artifact,omitempty" yaml:"artifact,omitempty"`
	Surface     string      `json:"surface,omitempty" yaml:"surface,omitempty"`
	RiskArea    string      `json:"risk_area,omitempty" yaml:"risk_area,omitempty"`
	Outcome     string      `json:"outcome,omitempty" yaml:"outcome,omitempty"`
	Decision    string      `json:"decision,omitempty" yaml:"decision,omitempty"`
	Reference   string      `json:"reference,omitempty" yaml:"reference,omitempty"`
	Operator    string      `json:"operator,omitempty" yaml:"operator,omitempty"`
	Value       any         `json:"value,omitempty" yaml:"value,omitempty"`
	Children    []Predicate `json:"children,omitempty" yaml:"children,omitempty"`
}

type FieldError struct {
	ObjectiveID string `json:"objective_id,omitempty"`
	Field       string `json:"field"`
	Message     string `json:"message"`
}

func (e FieldError) Error() string {
	if e.ObjectiveID != "" {
		return fmt.Sprintf("objective %q field %s: %s", e.ObjectiveID, e.Field, e.Message)
	}
	return fmt.Sprintf("field %s: %s", e.Field, e.Message)
}

type ValidationErrors []FieldError

func (e ValidationErrors) Error() string {
	parts := make([]string, len(e))
	for i := range e {
		parts[i] = e[i].Error()
	}
	return strings.Join(parts, "; ")
}

func Parse(raw []byte) (Definition, error) {
	var d Definition
	if len(raw) == 0 || len(raw) > MaxDefinitionBytes {
		return d, fmt.Errorf("workflow definition must be between 1 and %d bytes", MaxDefinitionBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return d, errors.New("workflow definition is empty")
	}
	if trimmed[0] == '{' {
		if err := rejectDuplicateJSON(trimmed); err != nil {
			return d, fmt.Errorf("parse workflow JSON: %w", err)
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&d); err != nil {
			return d, fmt.Errorf("parse workflow JSON: %w", err)
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			return d, errors.New("parse workflow JSON: trailing data")
		}
	} else {
		if err := rejectYAMLAliases(trimmed); err != nil {
			return d, fmt.Errorf("parse workflow YAML: %w", err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(trimmed))
		dec.KnownFields(true)
		if err := dec.Decode(&d); err != nil {
			return d, fmt.Errorf("parse workflow YAML: %w", err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			if err == nil {
				return d, errors.New("parse workflow YAML: multiple documents are not supported")
			}
			return d, fmt.Errorf("parse workflow YAML: %w", err)
		}
	}
	if errs := Validate(d); len(errs) != 0 {
		return d, errs
	}
	return d, nil
}

func rejectYAMLAliases(raw []byte) error {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return err
	}
	stack := []*yaml.Node{&root}
	visited := 0
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visited++
		if visited > 20000 {
			return errors.New("YAML node count exceeds 20000")
		}
		if node.Kind == yaml.AliasNode || node.Anchor != "" {
			return errors.New("YAML aliases and anchors are not supported")
		}
		stack = append(stack, node.Content...)
	}
	return nil
}

func rejectDuplicateJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := scanJSONValue(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return errors.New("trailing data")
		}
		return err
	}
	return nil
}

func scanJSONValue(dec *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("JSON nesting exceeds 64 levels")
	}
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, isDelim := token.(json.Delim)
	if !isDelim {
		return nil
	}
	switch delim {
	case '{':
		keys := map[string]bool{}
		for dec.More() {
			keyToken, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("object key is not a string")
			}
			if keys[key] {
				return fmt.Errorf("duplicate object key %q", key)
			}
			keys[key] = true
			if err := scanJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case '[':
		for dec.More() {
			if err := scanJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	default:
		return errors.New("unexpected JSON delimiter")
	}
}

func MarshalJSON(d Definition) ([]byte, error) {
	if errs := Validate(d); len(errs) != 0 {
		return nil, errs
	}
	return json.MarshalIndent(d, "", "  ")
}

func MarshalYAML(d Definition) ([]byte, error) {
	if errs := Validate(d); len(errs) != 0 {
		return nil, errs
	}
	return yaml.Marshal(d)
}

func Validate(d Definition) ValidationErrors {
	var errs ValidationErrors
	add := func(field, message string) { errs = append(errs, FieldError{Field: field, Message: message}) }
	if d.APIVersion != APIVersion {
		add("api_version", "must be "+APIVersion)
	}
	if d.Schema != 0 && d.Schema != 1 {
		add("schema_version", "only schema version 1 is supported")
	}
	if !workflowIDPattern.MatchString(d.ID) {
		add("id", "must be a lowercase identifier using letters, digits, underscore, or hyphen")
	}
	if strings.TrimSpace(d.Name) == "" || utf8.RuneCountInString(d.Name) > 120 {
		add("name", "is required and must be at most 120 characters")
	}
	if strings.TrimSpace(d.Description) == "" || utf8.RuneCountInString(d.Description) > 4000 {
		add("description", "is required and must be at most 4000 characters")
	}
	if !versionPattern.MatchString(d.Version) {
		add("version", "must use a numeric semantic version such as 1.0.0")
	}
	if d.Policy.Mode != "adaptive" && d.Policy.Mode != "strict" {
		add("policy.mode", "must be adaptive or strict")
	}
	if d.Resources.MaxIntents < 0 || d.Resources.MaxIntents > MaxIntents {
		add("resources.max_intents", fmt.Sprintf("must be 0 (default) or between 1 and %d", MaxIntents))
	}
	if d.Resources.MaxArtifactBytes < 0 || d.Resources.MaxArtifactBytes > 64<<20 {
		add("resources.max_artifact_bytes", "must be between 1 and 67108864 when set")
	}
	if len(d.Objectives) == 0 || len(d.Objectives) > MaxObjectives {
		add("objectives", fmt.Sprintf("must contain 1..%d objectives", MaxObjectives))
	}
	maxIntents := d.Resources.MaxIntents
	if maxIntents == 0 {
		maxIntents = 100
	}
	mandatoryObjectives := 0
	for _, objective := range d.Objectives {
		if objective.IsRequired() {
			mandatoryObjectives++
		}
	}
	if maxIntents > 0 && maxIntents < mandatoryObjectives {
		add("resources.max_intents", fmt.Sprintf("must allow at least one intent for each of the %d mandatory objectives", mandatoryObjectives))
	}
	if d.Inputs != nil {
		errs = append(errs, validateSchema(*d.Inputs, "inputs", 0)...)
		if d.Inputs.Type != "object" {
			add("inputs.type", "root input schema must have type object")
		}
		if d.Inputs.Secret {
			add("inputs.secret", "the root input object cannot be marked secret; mark individual properties instead")
		}
	}
	ids := make(map[string]Objective, len(d.Objectives))
	for i, o := range d.Objectives {
		base := fmt.Sprintf("objectives[%d]", i)
		if !workflowIDPattern.MatchString(o.ID) {
			errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "id", Message: "must be a lowercase identifier using letters, digits, underscore, or hyphen"})
		}
		if _, ok := ids[o.ID]; ok {
			errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "id", Message: "duplicate objective identifier"})
		}
		ids[o.ID] = o
		if strings.TrimSpace(o.Name) == "" {
			errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "name", Message: "is required"})
		}
		if o.Failure != "" && o.Failure != "block" && o.Failure != "continue" && o.Failure != "stop" {
			errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "failure", Message: "must be block, continue, or stop"})
		}
		seenDeps := map[string]bool{}
		for _, dep := range o.DependsOn {
			if dep == o.ID || seenDeps[dep] {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "depends_on", Message: "must not contain itself or duplicate dependencies"})
			}
			seenDeps[dep] = true
		}
		for _, pair := range []struct {
			field  string
			values []string
		}{
			{"capabilities.tools", o.Capabilities.Tools}, {"capabilities.required_tools", o.Capabilities.RequiredTools},
			{"capabilities.skills", o.Capabilities.Skills}, {"capabilities.required_skills", o.Capabilities.RequiredSkills},
			{"capabilities.agents", o.Capabilities.Agents}, {"capabilities.required_agents", o.Capabilities.RequiredAgents},
			{"capabilities.mcp_servers", o.Capabilities.MCPServers}, {"capabilities.mcp_tools", o.Capabilities.MCPTools},
		} {
			for _, value := range pair.values {
				if strings.TrimSpace(value) == "" || len(value) > 200 {
					errs = append(errs, FieldError{ObjectiveID: o.ID, Field: pair.field, Message: "contains an empty or oversized capability reference"})
				}
			}
		}
		if len(o.Capabilities.RequiredAgents) > 0 {
			errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "capabilities.required_agents", Message: "mandatory agent review is not available through ARTEX's current task-attributed review records; use advisory agents or a supported evidence predicate"})
		}
		for name, ref := range o.Inputs {
			if !workflowIDPattern.MatchString(name) {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: "input name is invalid"})
			}
			if _, ok := parseReference(ref); !ok {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: "must be one supported ${{ ... }} reference"})
			}
		}
		for name, out := range o.Outputs {
			field := "outputs." + name
			if !workflowIDPattern.MatchString(name) {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: field, Message: "output name is invalid"})
			}
			if !safeArtifactPath(out.Artifact) {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: field + ".artifact", Message: "must be a relative file path without traversal, globbing, or control characters"})
			}
			if out.Schema != nil {
				errs = append(errs, validateSchema(*out.Schema, base+"."+field+".schema", 0)...)
				if schemaContainsSecret(*out.Schema) {
					errs = append(errs, FieldError{ObjectiveID: o.ID, Field: field + ".schema", Message: "secret is only supported on workflow input values"})
				}
			}
		}
		if o.When != nil {
			errs = append(errs, validatePredicate(*o.When, o.ID, "when", 0)...)
			errs = append(errs, validateApplicabilityPredicate(*o.When, o.ID, "when")...)
		}
		if o.Completion != nil {
			errs = append(errs, validatePredicate(*o.Completion, o.ID, "completion", 0)...)
		}
		if o.Approval != nil {
			if o.Approval.Required && strings.TrimSpace(o.Approval.Question) == "" {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "approval.question", Message: "is required when approval is mandatory"})
			}
			if o.Approval.Required && o.Approval.Decision != "" && utf8.RuneCountInString(strings.TrimSpace(o.Approval.Decision)) < 12 {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "approval.decision", Message: "must contain at least 12 characters so ARTEX can bind it to a verified operator message"})
			}
			if len(o.Approval.Question) > 2000 || len(o.Approval.Decision) > 120 {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "approval", Message: "exceeds its size limit"})
			}
		}
	}
	for _, o := range d.Objectives {
		if o.When != nil {
			errs = append(errs, validatePredicateReferences(*o.When, o.ID, ids, o.DependsOn, d.Inputs)...)
		}
		for _, dep := range o.DependsOn {
			if _, ok := ids[dep]; !ok {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "depends_on", Message: fmt.Sprintf("objective %q does not exist", dep)})
			}
		}
		for name, ref := range o.Inputs {
			if r, ok := parseReference(ref); ok && r.Kind == "inputs" && !schemaHasPath(d.Inputs, r.PathParts) {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: fmt.Sprintf("workflow input %q is not declared", r.Path)})
			} else if ok && r.Kind == "inputs" && inputPathSecret(d.Inputs, r.PathParts) {
				errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: "secret inputs cannot be mapped into planner or worker context; use ARTEX's existing encrypted task credentials or tool configuration"})
			} else if ok && r.Kind == "objectives" {
				producer, exists := ids[r.ObjectiveID]
				if !exists {
					errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: fmt.Sprintf("objective %q does not exist", r.ObjectiveID)})
					continue
				}
				output, exists := producer.Outputs[r.OutputName]
				if !exists {
					errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: fmt.Sprintf("objective %q has no output %q", r.ObjectiveID, r.OutputName)})
				} else if len(r.PathParts) > 0 && !schemaHasPath(output.Schema, r.PathParts) {
					errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: fmt.Sprintf("output %q does not declare the referenced structured path", r.OutputName)})
				}
				if !contains(o.DependsOn, r.ObjectiveID) {
					errs = append(errs, FieldError{ObjectiveID: o.ID, Field: "inputs." + name, Message: "must declare the referenced objective in depends_on"})
				}
			}
		}
		if o.Completion != nil {
			errs = append(errs, validatePredicateReferences(*o.Completion, o.ID, ids, o.DependsOn, d.Inputs)...)
		}
	}
	if cycle := dependencyCycle(d.Objectives, ids); len(cycle) > 0 {
		for _, id := range cycle {
			errs = append(errs, FieldError{ObjectiveID: id, Field: "depends_on", Message: "dependency graph contains a cycle"})
		}
	}
	if raw, err := json.Marshal(d); err == nil && len(raw) > MaxDefinitionBytes {
		add("definition", fmt.Sprintf("serialized definition exceeds %d bytes", MaxDefinitionBytes))
	}
	return errs
}

func validateSchema(s ValueSchema, field string, depth int) ValidationErrors {
	var errs ValidationErrors
	add := func(f, m string) { errs = append(errs, FieldError{Field: f, Message: m}) }
	if depth > MaxInputDepth {
		add(field, "schema nesting exceeds the supported depth")
		return errs
	}
	switch s.Type {
	case "object":
		for _, name := range s.Required {
			if _, ok := s.Properties[name]; !ok {
				add(field+".required", fmt.Sprintf("property %q is not declared", name))
			}
		}
		for name, child := range s.Properties {
			if !workflowIDPattern.MatchString(name) {
				add(field+".properties", fmt.Sprintf("invalid property name %q", name))
			}
			errs = append(errs, validateSchema(child, field+".properties."+name, depth+1)...)
		}
	case "array":
		if s.Items == nil {
			add(field+".items", "is required for array schemas")
		} else {
			if schemaContainsSecret(*s.Items) {
				add(field+".items", "secret values inside arrays are not supported; mark a containing input property secret")
			}
			errs = append(errs, validateSchema(*s.Items, field+".items", depth+1)...)
		}
	case "string", "number", "integer", "boolean":
		if len(s.Properties) > 0 || len(s.Required) > 0 || s.Items != nil {
			add(field, "properties, required, and items are only valid for object or array schemas")
		}
	default:
		add(field+".type", "must be object, array, string, number, integer, or boolean")
	}
	if len(s.Enum) > 64 {
		add(field+".enum", "may contain at most 64 values")
	}
	if s.Default != nil {
		if _, err := validateValue(s, s.Default, field+".default", 0, false); err != nil {
			add(field+".default", err.Error())
		}
	}
	for i, value := range s.Enum {
		if _, err := validateValue(s, value, fmt.Sprintf("%s.enum[%d]", field, i), 0, false); err != nil {
			add(fmt.Sprintf("%s.enum[%d]", field, i), err.Error())
		}
	}
	if len(s.Description) > 1000 {
		add(field+".description", "must be at most 1000 characters")
	}
	if s.Secret && s.Default != nil {
		add(field+".default", "secret inputs may not use clear-text defaults")
	}
	return errs
}

func schemaContainsSecret(schema ValueSchema) bool {
	if schema.Secret {
		return true
	}
	for _, child := range schema.Properties {
		if schemaContainsSecret(child) {
			return true
		}
	}
	return schema.Items != nil && schemaContainsSecret(*schema.Items)
}

func validatePredicate(p Predicate, objectiveID, field string, depth int) ValidationErrors {
	var errs ValidationErrors
	add := func(f, m string) { errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: f, Message: m}) }
	if depth > MaxPredicateDepth {
		add(field, "predicate nesting exceeds the supported depth")
		return errs
	}
	switch p.Type {
	case "objective_completed":
		if p.ObjectiveID == "" {
			add(field+".objective_id", "is required")
		}
	case "fact_exists":
		if p.Source != "" && p.Source != "tool_output" && p.Source != "operator_input" {
			add(field+".source", "must be tool_output or operator_input")
		}
		if len(p.Contains) > 500 {
			add(field+".contains", "must be at most 500 characters")
		}
	case "artifact_exists":
		if p.Artifact == "" {
			add(field+".artifact", "must reference objective.output")
		}
	case "tool_execution_succeeded":
		if strings.TrimSpace(p.Tool) == "" {
			add(field+".tool", "is required")
		}
	case "review_exists":
		add(field+".type", "attributable agent review records are not available in the current task execution path")
	case "coverage_record_exists":
		if strings.TrimSpace(p.Surface) == "" || strings.TrimSpace(p.RiskArea) == "" {
			add(field, "surface and risk_area are required")
		}
		if p.Outcome != "" && p.Outcome != "reported" && p.Outcome != "no_issue_found" && p.Outcome != "ruled_out" && p.Outcome != "not_applicable" && p.Outcome != "needs_follow_up" {
			add(field+".outcome", "must be a supported ARTEX coverage outcome")
		}
	case "operator_approved":
		if strings.TrimSpace(p.Decision) == "" {
			add(field+".decision", "is required")
		}
	case "value_equals", "number_compare":
		if _, ok := parseReference(p.Reference); !ok {
			add(field+".reference", "must be a supported ${{ ... }} reference")
		}
		if p.Value == nil {
			add(field+".value", "is required")
		}
		if p.Type == "number_compare" && !numericPredicateValue(p.Value) {
			add(field+".value", "must be a finite number")
		}
		if p.Type == "number_compare" && p.Operator != "gt" && p.Operator != "gte" && p.Operator != "lt" && p.Operator != "lte" {
			add(field+".operator", "must be gt, gte, lt, or lte")
		}
	case "and", "or":
		if len(p.Children) < 1 || len(p.Children) > 16 {
			add(field+".children", "must contain 1..16 predicates")
		}
		for i := range p.Children {
			errs = append(errs, validatePredicate(p.Children[i], objectiveID, fmt.Sprintf("%s.children[%d]", field, i), depth+1)...)
		}
	case "not":
		if len(p.Children) != 1 {
			add(field+".children", "must contain exactly one predicate")
		}
		for i := range p.Children {
			errs = append(errs, validatePredicate(p.Children[i], objectiveID, fmt.Sprintf("%s.children[%d]", field, i), depth+1)...)
		}
	default:
		add(field+".type", "is unsupported")
	}
	return errs
}

func validateApplicabilityPredicate(p Predicate, objectiveID, field string) ValidationErrors {
	var errs ValidationErrors
	add := func(f, m string) { errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: f, Message: m}) }
	switch p.Type {
	case "and", "or", "not":
		for i, child := range p.Children {
			errs = append(errs, validateApplicabilityPredicate(child, objectiveID, fmt.Sprintf("%s.children[%d]", field, i))...)
		}
	case "value_equals", "number_compare":
		ref, ok := parseReference(p.Reference)
		if !ok || ref.Kind != "inputs" {
			add(field+".reference", "conditions may reference declared workflow inputs only")
		}
	default:
		add(field+".type", "conditions may use value_equals, number_compare, and, or, or not only")
	}
	return errs
}

func validatePredicateReferences(p Predicate, objectiveID string, objectives map[string]Objective, deps []string, inputSchema *ValueSchema) ValidationErrors {
	var errs ValidationErrors
	if p.Type == "objective_completed" {
		if _, ok := objectives[p.ObjectiveID]; !ok {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.objective_id", Message: fmt.Sprintf("objective %q does not exist", p.ObjectiveID)})
		} else if !contains(deps, p.ObjectiveID) {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.objective_id", Message: "must also be listed in depends_on"})
		}
	}
	if p.Type == "artifact_exists" {
		if r, ok := parseReference(p.Artifact); !ok || r.Kind != "objectives" || len(r.PathParts) != 0 {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.artifact", Message: "must reference a declared objective output"})
		} else if producer, exists := objectives[r.ObjectiveID]; !exists {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.artifact", Message: fmt.Sprintf("objective %q does not exist", r.ObjectiveID)})
		} else if _, exists := producer.Outputs[r.OutputName]; !exists {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.artifact", Message: fmt.Sprintf("objective %q has no output %q", r.ObjectiveID, r.OutputName)})
		} else if !contains(deps, r.ObjectiveID) {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.artifact", Message: "must also list the producer in depends_on"})
		}
	}
	if p.Type == "value_equals" || p.Type == "number_compare" {
		r, refOK := parseReference(p.Reference)
		var valueSchema *ValueSchema
		if refOK && r.Kind == "inputs" && !schemaHasPath(inputSchema, r.PathParts) {
			errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: fmt.Sprintf("workflow input path %q is not declared", r.Path)})
		} else if refOK && r.Kind == "inputs" {
			valueSchema = schemaAtPath(inputSchema, r.PathParts)
		} else if refOK && r.Kind == "task" {
			valueSchema = &ValueSchema{Type: "string"}
		} else if refOK && r.Kind == "objectives" {
			if producer, exists := objectives[r.ObjectiveID]; !exists {
				errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: fmt.Sprintf("objective %q does not exist", r.ObjectiveID)})
			} else if output, exists := producer.Outputs[r.OutputName]; !exists {
				errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: fmt.Sprintf("objective %q has no output %q", r.ObjectiveID, r.OutputName)})
			} else if len(r.PathParts) > 0 && !schemaHasPath(output.Schema, r.PathParts) {
				errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: fmt.Sprintf("output %q does not declare the referenced structured path", r.OutputName)})
			} else {
				if len(r.PathParts) > 0 {
					valueSchema = schemaAtPath(output.Schema, r.PathParts)
				} else {
					valueSchema = output.Schema
				}
				if !contains(deps, r.ObjectiveID) {
					errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: "must list the referenced objective in depends_on"})
				}
			}
		}
		if p.Type == "number_compare" {
			if valueSchema == nil {
				errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: "numeric comparisons require a declared numeric input or output schema"})
			} else if valueSchema.Type != "number" && valueSchema.Type != "integer" {
				errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.reference", Message: fmt.Sprintf("numeric comparison cannot use a %s value", valueSchema.Type)})
			}
		} else if valueSchema != nil {
			if _, err := validateValue(*valueSchema, p.Value, "completion.value", 0, false); err != nil {
				errs = append(errs, FieldError{ObjectiveID: objectiveID, Field: "completion.value", Message: err.Error()})
			}
		}
	}
	for _, child := range p.Children {
		errs = append(errs, validatePredicateReferences(child, objectiveID, objectives, deps, inputSchema)...)
	}
	return errs
}

type Reference struct {
	Kind, ObjectiveID, OutputName, Path string
	PathParts                           []string
}

func parseReference(s string) (Reference, bool) {
	m := refPattern.FindStringSubmatch(strings.TrimSpace(s))
	if len(m) != 2 {
		return Reference{}, false
	}
	parts := strings.Split(m[1], ".")
	if len(parts) >= 2 && parts[0] == "inputs" && validRefParts(parts[1:]) {
		return Reference{Kind: "inputs", Path: strings.Join(parts[1:], "."), PathParts: append([]string(nil), parts[1:]...)}, true
	}
	if len(parts) >= 4 && parts[0] == "objectives" && parts[2] == "outputs" && workflowIDPattern.MatchString(parts[1]) && workflowIDPattern.MatchString(parts[3]) && validRefParts(parts[4:]) {
		return Reference{Kind: "objectives", ObjectiveID: parts[1], OutputName: parts[3], Path: strings.Join(parts[4:], "."), PathParts: append([]string(nil), parts[4:]...)}, true
	}
	if len(parts) == 2 && parts[0] == "task" && (parts[1] == "workspace" || parts[1] == "description" || parts[1] == "goal") {
		return Reference{Kind: "task", Path: parts[1]}, true
	}
	return Reference{}, false
}

func safeArtifactPath(s string) bool {
	if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 240 || strings.ContainsAny(s, "\x00\r\n*?[]{}:\\") {
		return false
	}
	if strings.Contains(s, "\\") || path.IsAbs(s) {
		return false
	}
	clean := path.Clean(s)
	return clean == s && clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

func dependencyCycle(items []Objective, byID map[string]Objective) []string {
	state := map[string]uint8{}
	stack := []string{}
	cycleSet := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if state[id] == 2 {
			return
		}
		if state[id] == 1 {
			for i := len(stack) - 1; i >= 0; i-- {
				cycleSet[stack[i]] = true
				if stack[i] == id {
					break
				}
			}
			return
		}
		state[id] = 1
		stack = append(stack, id)
		for _, dep := range byID[id].DependsOn {
			if _, ok := byID[dep]; ok {
				visit(dep)
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
	}
	for _, item := range items {
		visit(item.ID)
	}
	out := make([]string, 0, len(cycleSet))
	for id := range cycleSet {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func schemaHasPath(schema *ValueSchema, parts []string) bool {
	return len(parts) > 0 && schemaAtPath(schema, parts) != nil
}

func schemaAtPath(schema *ValueSchema, parts []string) *ValueSchema {
	if schema == nil {
		return nil
	}
	current := schema
	for _, part := range parts {
		if current.Type == "array" {
			if _, err := strconv.Atoi(part); err != nil || current.Items == nil {
				return nil
			}
			current = current.Items
			continue
		}
		if current.Type != "object" {
			return nil
		}
		child, ok := current.Properties[part]
		if !ok {
			return nil
		}
		current = &child
	}
	return current
}

func numericPredicateValue(value any) bool {
	switch v := value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case float32:
		return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0)
	case json.Number:
		n, err := v.Float64()
		return err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	default:
		return false
	}
}

func validRefParts(parts []string) bool {
	for _, part := range parts {
		if !refPartPattern.MatchString(part) {
			return false
		}
	}
	return true
}

// ValidateInputs applies defaults, rejects undeclared fields, and returns a
// copy containing only validated values. Secret values are accepted in memory;
// callers must use the existing encrypted secret store before persistence.
func ValidateInputs(schema *ValueSchema, input map[string]any) (map[string]any, error) {
	if schema == nil {
		if len(input) != 0 {
			return nil, errors.New("workflow does not declare inputs")
		}
		return map[string]any{}, nil
	}
	value, err := validateValue(*schema, input, "inputs", 0, true)
	if err != nil {
		return nil, err
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("inputs must be an object")
	}
	return obj, nil
}

// SplitTaskSnapshot removes values marked secret from the JSON snapshot and
// returns them in a separate object for encrypted persistence. The shape of
// the secret object mirrors the declared input schema.
func SplitTaskSnapshot(snapshot TaskSnapshot) (TaskSnapshot, map[string]any) {
	public := snapshot
	var secrets map[string]any
	public.Inputs, secrets = splitInputValues(snapshot.Definition.Inputs, snapshot.Inputs)
	if public.Inputs == nil {
		public.Inputs = map[string]any{}
	}
	if secrets == nil {
		secrets = map[string]any{}
	}
	return public, secrets
}

// MergeTaskSnapshot restores encrypted input values after the database layer
// decrypts them. The returned snapshot is in-memory only.
func MergeTaskSnapshot(snapshot TaskSnapshot, secrets map[string]any) TaskSnapshot {
	snapshot.Inputs = mergeInputValues(snapshot.Definition.Inputs, snapshot.Inputs, secrets)
	if snapshot.Inputs == nil {
		snapshot.Inputs = map[string]any{}
	}
	return snapshot
}

func splitInputValues(schema *ValueSchema, values map[string]any) (map[string]any, map[string]any) {
	if schema == nil || schema.Type != "object" {
		return cloneMap(values), map[string]any{}
	}
	public, secrets := map[string]any{}, map[string]any{}
	for name, value := range values {
		child, ok := schema.Properties[name]
		if !ok {
			continue
		}
		if child.Secret {
			secrets[name] = value
			continue
		}
		if child.Type == "object" {
			obj, ok := value.(map[string]any)
			if ok {
				pub, sec := splitInputValues(&child, obj)
				if len(pub) > 0 {
					public[name] = pub
				}
				if len(sec) > 0 {
					secrets[name] = sec
				}
				continue
			}
		}
		public[name] = value
	}
	return public, secrets
}

func mergeInputValues(schema *ValueSchema, public, secrets map[string]any) map[string]any {
	if schema == nil || schema.Type != "object" {
		return cloneMap(public)
	}
	out := cloneMap(public)
	if out == nil {
		out = map[string]any{}
	}
	for name, child := range schema.Properties {
		if child.Secret {
			if value, ok := secrets[name]; ok {
				out[name] = value
			}
			continue
		}
		if child.Type == "object" {
			pub, _ := public[name].(map[string]any)
			sec, _ := secrets[name].(map[string]any)
			if len(sec) > 0 {
				out[name] = mergeInputValues(&child, pub, sec)
			}
		}
	}
	return out
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func RedactedInputs(schema *ValueSchema, values map[string]any) map[string]any {
	public, secrets := splitInputValues(schema, values)
	if public == nil {
		public = map[string]any{}
	}
	redactSecrets(schema, public, secrets)
	return public
}

func redactSecrets(schema *ValueSchema, public, secrets map[string]any) {
	if schema == nil {
		return
	}
	for name, value := range secrets {
		child := schema.Properties[name]
		if child.Secret {
			public[name] = "[REDACTED]"
			continue
		}
		if child.Type == "object" {
			pub, _ := public[name].(map[string]any)
			sec, _ := value.(map[string]any)
			if pub == nil {
				pub = map[string]any{}
				public[name] = pub
			}
			redactSecrets(&child, pub, sec)
		}
	}
}

func validateValue(schema ValueSchema, value any, field string, depth int, applyDefaults bool) (any, error) {
	if value == nil && applyDefaults {
		value = schema.Default
	}
	if value == nil {
		return nil, fmt.Errorf("%s is required", field)
	}
	if depth > MaxInputDepth {
		return nil, fmt.Errorf("%s exceeds the supported nesting depth", field)
	}
	valid := false
	switch schema.Type {
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s must be an object", field)
		}
		out := make(map[string]any, len(schema.Properties))
		for key := range obj {
			if _, ok := schema.Properties[key]; !ok {
				return nil, fmt.Errorf("%s.%s is not declared", field, key)
			}
		}
		for _, name := range schema.Required {
			if _, ok := obj[name]; !ok {
				if !applyDefaults || schema.Properties[name].Default == nil {
					return nil, fmt.Errorf("%s.%s is required", field, name)
				}
			}
		}
		for name, child := range schema.Properties {
			v, exists := obj[name]
			if !exists && applyDefaults {
				v = child.Default
			}
			if v == nil {
				continue
			}
			checked, err := validateValue(child, v, field+"."+name, depth+1, applyDefaults)
			if err != nil {
				return nil, err
			}
			out[name] = checked
		}
		value, valid = out, true
	case "array":
		arr, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("%s must be an array", field)
		}
		if len(arr) > 256 {
			return nil, fmt.Errorf("%s contains too many items", field)
		}
		out := make([]any, len(arr))
		for i, item := range arr {
			checked, err := validateValue(*schema.Items, item, fmt.Sprintf("%s[%d]", field, i), depth+1, applyDefaults)
			if err != nil {
				return nil, err
			}
			out[i] = checked
		}
		value, valid = out, true
	case "string":
		v, ok := value.(string)
		valid = ok && utf8.RuneCountInString(v) <= 4000
	case "boolean":
		_, valid = value.(bool)
	case "number":
		switch value.(type) {
		case float64, float32, int, int64, json.Number:
			valid = true
		}
	case "integer":
		switch v := value.(type) {
		case int, int64, json.Number:
			valid = true
		case float64:
			valid = v == float64(int64(v))
		}
	}
	if !valid {
		return nil, fmt.Errorf("%s must be %s", field, schema.Type)
	}
	if len(schema.Enum) > 0 {
		matched := false
		for _, item := range schema.Enum {
			left, _ := json.Marshal(item)
			right, _ := json.Marshal(value)
			if bytes.Equal(left, right) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("%s is not one of the allowed values", field)
		}
	}
	return value, nil
}
