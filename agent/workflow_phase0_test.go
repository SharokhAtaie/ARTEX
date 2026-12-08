package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// TestPhaseZeroWorkflowPrerequisitesAreAdvisory records the baseline behavior
// before workflow enforcement is added: the planner's todo scratchpad is not
// connected to the durable intent admission path.
func TestPhaseZeroWorkflowPrerequisitesAreAdvisory(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	for _, tc := range []struct {
		name     string
		withTodo bool
	}{{name: "autonomous baseline"}, {name: "methodology instructions and todo", withTodo: true}} {
		t.Run(tc.name, func(t *testing.T) {
			expID, err := d.CreateExploration("workflow phase zero fixture", "complete stage A before stage B")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
			store := d.Exploration(expID)
			if tc.withTodo {
				// Give the existing planner scratchpad the stated serial prerequisite.
				// The same add_intent path below does not consult the TodoStore.
				todos := actool.NewTodoStore()
				if result, err := todos.Tool().Call(context.Background(), json.RawMessage(`{"todos":[{"content":"stage A","status":"in_progress"},{"content":"stage B","status":"pending"}]}`), nil); err != nil || result.IsError {
					t.Fatalf("could not seed baseline planner todos: result=%+v err=%v", result, err)
				}
				if got := todos.List(); len(got) != 2 || got[0].Status != actool.TodoInProgress || got[1].Status != actool.TodoPending {
					t.Fatalf("baseline todo prerequisites were not retained: %+v", got)
				}
			}
			tools := NewToolSet(store, "planner").PlannerTools()
			var addIntent actool.CoreTool
			for _, tool := range tools {
				if tool.Name() == "add_intent" {
					addIntent = tool
					break
				}
			}
			if addIntent.Name() == "" {
				t.Fatal("planner add_intent tool is unavailable")
			}

			result, err := addIntent.Call(context.Background(), json.RawMessage(`{"summary":"execute stage B before stage A"}`), nil)
			if err != nil {
				t.Fatalf("add_intent transport error: %v", err)
			}
			if result.IsError {
				t.Fatalf("baseline unexpectedly enforced a workflow prerequisite: %s", result.Flatten())
			}
			var intentID int64
			if _, err := fmt.Sscanf(strings.TrimSpace(result.Flatten()), "intent created: %d", &intentID); err != nil || intentID <= 0 {
				t.Fatalf("could not read created intent id from %q: %v", result.Flatten(), err)
			}
			intent, err := store.GetNode(intentID)
			if err != nil {
				t.Fatal(err)
			}
			if intent == nil || intent.Kind != "intent" || intent.State != "open" {
				t.Fatalf("durable frontier did not accept the un-gated intent: %+v", intent)
			}
		})
	}
}
