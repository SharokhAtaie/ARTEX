package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// hasSkillTool reports whether the packed tool set contains the Skill meta-tool.
func hasSkillTool(tools []actool.CoreTool) bool {
	for _, t := range tools {
		if t.Name() == "Skill" {
			return true
		}
	}
	return false
}

// TestAssembleVisibleSkill verifies a filesystem skill made visible to an agent is
// packed into that agent's tool set (as the single Skill meta-tool) via the wired
// ToolAugment hook. Skills live on disk under skillDir; visibility is a per-agent
// (agent × skill_name) row keyed by the skill's directory name.
func TestAssembleVisibleSkillAndStrictWorkflowScope(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer pg.Close()

	// Filesystem skill fixture: <skillDir>/t-assemble/SKILL.md. The directory name
	// (t-assemble) is the visibility key matched against AgentSkillNames.
	skillDir := t.TempDir()
	const skillName = "t-assemble"
	if err := os.MkdirAll(filepath.Join(skillDir, skillName), 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: t-assemble\ndescription: do the thing\n---\ndo the thing"
	if err := os.WriteFile(filepath.Join(skillDir, skillName, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	wireAgentAugment(pg, skillDir, nil, ExecPrivilege{}, nil)
	t.Cleanup(func() { agent.SetToolAugment(nil) })

	ag, _ := pg.GetAgentByKey("planner")
	if ag == nil {
		t.Fatal("planner agent missing")
	}

	// Isolate this test from whatever skill visibility the planner already has in the
	// shared DB: clear it now, restore it on cleanup.
	orig, _ := pg.AgentSkillNames(ag.ID)
	if err := pg.SetAgentSkillVisibility(ag.ID, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.SetAgentSkillVisibility(ag.ID, orig) })

	// before: skill not visible → no Skill meta-tool
	extra, _, cleanup := agent.ToolAugment()(context.Background(), "planner")
	cleanup()
	if hasSkillTool(extra) {
		t.Fatalf("expected no Skill meta-tool before the skill is made visible")
	}

	// make the skill visible to planner
	if err := pg.ToggleSkillVisibility(ag.ID, skillName, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.ToggleSkillVisibility(ag.ID, skillName, false) })

	// after: the Skill meta-tool is packed in
	extra, _, cleanup = agent.ToolAugment()(context.Background(), "planner")
	defer cleanup()
	if !hasSkillTool(extra) {
		t.Fatalf("expected the Skill meta-tool after making the skill visible")
	}

	// AugmentTools appends extra to base without filtering base
	combined, _, c2 := agent.AugmentTools(context.Background(), "planner", nil)
	defer c2()
	if !hasSkillTool(combined) {
		t.Fatalf("AugmentTools should surface the Skill meta-tool")
	}

	// Strict workflow context narrows the worker's already-visible skills to
	// those selected for this objective.
	const hiddenSkill = "t-assemble-hidden"
	if err := os.MkdirAll(filepath.Join(skillDir, hiddenSkill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, hiddenSkill, "SKILL.md"), []byte("---\nname: hidden\ndescription: hidden\n---\nhidden"), 0o644); err != nil {
		t.Fatal(err)
	}
	worker, _ := pg.GetAgentByKey("worker")
	if worker == nil {
		t.Fatal("worker agent missing")
	}
	origWorkerSkills, _ := pg.AgentSkillNames(worker.ID)
	origWorkerMCP, _ := pg.AgentVisible(worker.ID, "mcp")
	if err := pg.SetAgentSkillVisibility(worker.ID, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.SetAgentSkillVisibility(worker.ID, origWorkerSkills) })
	for _, id := range origWorkerMCP {
		if err := pg.ToggleVisibility(worker.ID, "mcp", id, false); err != nil {
			t.Fatal(err)
		}
		id := id
		t.Cleanup(func() { _ = pg.ToggleVisibility(worker.ID, "mcp", id, true) })
	}
	for _, name := range []string{skillName, hiddenSkill} {
		if err := pg.ToggleSkillVisibility(worker.ID, name, true); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pg.ToggleSkillVisibility(worker.ID, name, false) })
	}
	scope := agent.WorkflowCapabilityScope{Skills: []string{skillName}}
	workerExtra, workerDef, workerCleanup := agent.ToolAugment()(agent.WithWorkflowCapabilityScope(context.Background(), scope), "worker")
	defer workerCleanup()
	if !hasSkillTool(workerExtra) || !strings.Contains(workerDef.SkillIndex, skillName) || strings.Contains(workerDef.SkillIndex, hiddenSkill) {
		t.Fatalf("strict workflow skill visibility scope: skill_tool=%v index=%q", hasSkillTool(workerExtra), workerDef.SkillIndex)
	}
}
