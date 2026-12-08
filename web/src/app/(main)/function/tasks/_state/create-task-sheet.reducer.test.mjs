import { createTaskSheetReducer, initialCreateTaskSheetState } from "./create-task-sheet.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("workflow selection and typed inputs are kept with the task draft, then reset after creation", () => {
  let state = createTaskSheetReducer(initialCreateTaskSheetState, {
    type: "formFieldChanged",
    patch: { workflowID: 8, workflowMode: "strict", workflowInputs: { depth: "deep", port: 443 } },
  });
  assert.equal(state.form.workflowID, 8);
  assert.equal(state.form.workflowMode, "strict");
  assert.deepEqual(state.form.workflowInputs, { depth: "deep", port: 443 });

  state = createTaskSheetReducer(state, { type: "taskCreated" });
  assert.equal(state.form.workflowID, null);
  assert.equal(state.form.workflowMode, "adaptive");
  assert.deepEqual(state.form.workflowInputs, {});
});
