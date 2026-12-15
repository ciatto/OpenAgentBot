package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSkillRuntimeProgressiveDisclosureAndTelemetry(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Engineer", Nickname: "engineer"})
	if err != nil {
		t.Fatal(err)
	}

	relevant, err := parseAgentSkillMD(`---
name: react-performance
description: Improve React rendering performance and component efficiency.
metadata:
  version: "1.0.0"
---
Inspect render boundaries, memoization and expensive component work. Verify the improvement with measurements.
`)
	if err != nil {
		t.Fatal(err)
	}
	relevant.BotID = ""
	relevant.SourceRef = "https://github.com/example/skills/tree/main/react-performance"
	if _, err = a.saveSkill(ctx, who, relevant, task{}); err != nil {
		t.Fatal(err)
	}

	irrelevant, err := parseAgentSkillMD(`---
name: postgres-indexing
description: Diagnose PostgreSQL query plans and indexes.
---
Inspect EXPLAIN ANALYZE and index selectivity before changing database indexes.
`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.saveSkill(ctx, who, irrelevant, task{}); err != nil {
		t.Fatal(err)
	}

	work, err := a.workContextRelevantForTask(ctx, who.workspace, bot.ID, "Improve React rendering performance", "task_skill_test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(work, "react-performance") || !strings.Contains(work, "memoization") {
		t.Fatalf("relevant skill was not progressively loaded: %q", work)
	}
	if strings.Contains(work, "postgres-indexing") || strings.Contains(work, "EXPLAIN ANALYZE") {
		t.Fatalf("irrelevant skill leaked into context: %q", work)
	}

	var uses, count int64
	if err = a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_skill_usages WHERE workspace_id=$1 AND task_id=$2", who.workspace, "task_skill_test").Scan(&uses); err != nil {
		t.Fatal(err)
	}
	if uses != 1 {
		t.Fatalf("expected one skill usage event, got %d", uses)
	}
	if err = a.db.pool.QueryRow(ctx, "SELECT usage_count FROM bot_skills WHERE workspace_id=$1 AND name='react-performance'", who.workspace).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected usage_count=1, got %d", count)
	}

	list, err := a.skills(ctx, who.workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range list {
		if skill.Procedure != "" {
			t.Fatalf("workspace snapshot exposed full procedure for %s", skill.Name)
		}
	}
}

func TestSkillImportCannotForgeOfficialTrust(t *testing.T) {
	a := testDB(t)
	ctx := context.Background()
	who := testActor(t, a)
	payload, err := json.Marshal(skillImportRequest{
		SourceKind: "official",
		TrustLevel: "official",
		SourceRef:  "https://github.com/example/community-skill",
		SkillMD:    "---\nname: community-import\ndescription: Community-provided troubleshooting procedure.\n---\nInspect evidence before changing anything.",
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/skills/import", strings.NewReader(string(payload)))
	res := httptest.NewRecorder()
	a.importSkillHTTP(res, req, who)
	if res.Code != 201 {
		t.Fatalf("import failed: %d %s", res.Code, res.Body.String())
	}
	var sourceKind, trust string
	if err := a.db.pool.QueryRow(ctx, "SELECT source_kind,trust_level FROM bot_skills WHERE workspace_id=$1 AND name='community-import'", who.workspace).Scan(&sourceKind, &trust); err != nil {
		t.Fatal(err)
	}
	if sourceKind != "community" || trust != "community" {
		t.Fatalf("self-service import forged trust: source=%s trust=%s", sourceKind, trust)
	}
}
