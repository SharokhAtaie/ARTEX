-- Reusable Workflow definitions extend the existing task-template store. Tasks
-- retain an immutable snapshot, while objective state remains in the
-- exploration graph. Secret inputs are ciphertext only in PostgreSQL.
ALTER TABLE task_templates ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'template';
ALTER TABLE task_templates ADD COLUMN IF NOT EXISTS workflow_id TEXT;
ALTER TABLE task_templates ADD COLUMN IF NOT EXISTS workflow_definition JSONB;
ALTER TABLE task_templates DROP CONSTRAINT IF EXISTS task_templates_kind_check;
ALTER TABLE task_templates ADD CONSTRAINT task_templates_kind_check CHECK (kind IN ('template','workflow'));
CREATE UNIQUE INDEX IF NOT EXISTS uq_task_templates_workflow_id ON task_templates(workflow_id) WHERE kind='workflow';

CREATE TABLE IF NOT EXISTS task_workflows (
    task_id       BIGINT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    definition_id BIGINT REFERENCES task_templates(id) ON DELETE SET NULL,
    snapshot      JSONB NOT NULL,
    secret_inputs TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_task_workflows_definition ON task_workflows(definition_id, task_id)
    WHERE definition_id IS NOT NULL;
