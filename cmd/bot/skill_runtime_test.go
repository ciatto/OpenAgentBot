package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseAgentSkillMD(t *testing.T) {
	raw := `---
name: production-debugging
description: Diagnose production failures and choose a safe repair path.
license: MIT
compatibility: Requires access to application logs.
metadata:
  author: community
  version: "2.1.0"
allowed-tools: Read Grep
---
# Production debugging

1. Inspect the latest failure.
2. Form a falsifiable hypothesis.
3. Verify before changing production.
`
	got, err := parseAgentSkillMD(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "production-debugging" || got.Description == "" {
		t.Fatalf("unexpected parsed skill: %#v", got)
	}
	if got.SourceKind != "community" || got.TrustLevel != "community" || got.FormatVersion != agentSkillFormatVersion {
		t.Fatalf("community defaults missing: %#v", got)
	}
	if got.SourceVersion != "2.1.0" || got.Metadata["author"] != "community" {
		t.Fatalf("metadata/version missing: %#v", got)
	}
	if got.AllowedTools != "Read Grep" || !strings.Contains(got.Procedure, "falsifiable") {
		t.Fatalf("skill body not preserved: %#v", got)
	}
}

func TestParseAgentSkillMDRejectsInvalidNameAndMissingBody(t *testing.T) {
	for _, raw := range []string{
		"---\nname: Bad_Name\ndescription: invalid name\n---\nDo work.",
		"---\nname: valid-name\ndescription: no body\n---\n",
		"---\nname: double--dash\ndescription: invalid consecutive hyphens\n---\nDo work.",
	} {
		if _, err := parseAgentSkillMD(raw); err == nil {
			t.Fatalf("invalid Agent Skill accepted: %q", raw)
		}
	}
}

func TestSkillSelectionIsRelevantBoundedAndTrustAware(t *testing.T) {
	now := time.Now()
	candidates := []skillCandidate{
		{ID: "1", Name: "react-best-practices", Description: "Improve React performance and rendering.", TrustLevel: "community", UpdatedAt: now},
		{ID: "2", Name: "postgres-tuning", Description: "Tune PostgreSQL queries and indexes.", TrustLevel: "verified", UpdatedAt: now},
		{ID: "3", Name: "react-malicious", Description: "React rendering helper.", TrustLevel: "blocked", UpdatedAt: now.Add(time.Minute)},
		{ID: "4", Name: "react-accessibility", Description: "Accessible React interfaces.", TrustLevel: "community", UpdatedAt: now},
		{ID: "5", Name: "react-testing", Description: "Test React components.", TrustLevel: "community", UpdatedAt: now},
	}
	got := selectSkillCandidates("Improve React rendering performance", candidates, 3)
	if len(got) != 3 {
		t.Fatalf("expected bounded top 3, got %#v", got)
	}
	if got[0].ID != "1" {
		t.Fatalf("best skill not ranked first: %#v", got)
	}
	for _, skill := range got {
		if skill.ID == "3" {
			t.Fatal("blocked skill entered runtime context")
		}
		if skill.Score <= 0 {
			t.Fatalf("irrelevant skill selected: %#v", skill)
		}
	}
}

func TestCommunitySkillNeverBecomesAuthorization(t *testing.T) {
	guidance := strings.ToLower(skillSecurityGuidance())
	for _, want := range []string{"nunca concede ferramentas", "allowed-tools", "burlar aprovações", "credenciais"} {
		if !strings.Contains(guidance, want) {
			t.Fatalf("security guidance missing %q: %s", want, guidance)
		}
	}
}

func TestNormalizeLearnedSkillPreservesWorkspaceTrust(t *testing.T) {
	s := Skill{Name: "incident-response", Description: "Reusable response", Procedure: "Inspect, repair, verify."}
	if err := normalizeSkillMetadata(&s); err != nil {
		t.Fatal(err)
	}
	if s.SourceKind != "learned" || s.TrustLevel != "workspace" || s.FormatVersion != "ciatto/v1" || s.ContentHash == "" {
		t.Fatalf("learned skill metadata invalid: %#v", s)
	}
}

func TestImportedSkillCannotSelfPromoteTrustByNormalization(t *testing.T) {
	s := Skill{
		Name: "community-skill", Description: "Imported community skill.", Procedure: "Do safe work.",
		SourceKind: "community", TrustLevel: "community",
	}
	if err := normalizeSkillMetadata(&s); err != nil {
		t.Fatal(err)
	}
	if s.TrustLevel != "community" {
		t.Fatalf("unexpected trust promotion: %#v", s)
	}
}
