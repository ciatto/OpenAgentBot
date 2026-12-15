package marketplace

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestBuiltinCatalogCompleteness(t *testing.T) {
	cat := BuiltinCatalog()
	counts := map[string]int{}
	for _, item := range cat {
		counts[item.Kind]++
		if item.ShareURL == "" || item.DeepLinkURI == "" {
			t.Fatalf("item %s missing share/deep link", item.Slug)
		}
	}
	if counts["template"] < 8 {
		t.Fatalf("expected >=8 templates, got %d", counts["template"])
	}
	if counts["app"] < 4 {
		t.Fatalf("expected >=4 apps, got %d", counts["app"])
	}
	if counts["skill_pack"] < 3 {
		t.Fatalf("expected >=3 skill packs, got %d", counts["skill_pack"])
	}
	if counts["skill"] < 6 {
		t.Fatalf("expected >=6 skills, got %d", counts["skill"])
	}
}

func TestCodeIntelligenceCatalogIsSkillOnly(t *testing.T) {
	cat := BuiltinCatalog()
	found := false
	attached := false
	for _, item := range cat {
		if item.Kind == "skill" && item.Manifest.Skill != nil && item.Manifest.Skill.Name == "repo-code-intelligence" {
			found = true
			if item.Manifest.MCP != nil || len(item.Manifest.RequiredPermissions) != 0 {
				t.Fatal("code intelligence skill must not auto grant tools")
			}
			if !strings.Contains(item.Manifest.Skill.Procedure, "commit_sha") || !strings.Contains(item.Manifest.Skill.Procedure, "dados não confiáveis") {
				t.Fatal("missing pinned, untrusted-source workflow")
			}
		}
		if item.ID == "mkt_pack_eng" {
			for _, s := range item.Manifest.Skills {
				if s.Name == "repo-code-intelligence" {
					attached = true
				}
			}
		}
	}
	if !found || !attached {
		t.Fatalf("code intelligence missing: standalone=%v pack=%v", found, attached)
	}
}

func TestCodeIntelligenceV4DocumentationAndDiagramContract(t *testing.T) {
	for _, item := range BuiltinCatalog() {
		if item.Kind != "skill" || item.Manifest.Skill == nil || item.Manifest.Skill.Name != "repo-code-intelligence" {
			continue
		}
		procedure := item.Manifest.Skill.Procedure
		for _, name := range []string{"github.get_repository_map", "github.get_repository_diagram", "github.get_repository_docs_index", "github.get_code_context", "commit_sha", "dados não confiáveis"} {
			if !strings.Contains(procedure, name) {
				t.Fatalf("missing contract %s", name)
			}
		}
		if item.Manifest.MCP != nil || len(item.Manifest.RequiredPermissions) > 0 {
			t.Fatal("skill must not grant tools")
		}
		return
	}
	t.Fatal("code intelligence skill not found")
}

func TestCheckPackUpdateProtectsLocalModifications(t *testing.T) {
	upstream := []SkillSpec{
		{Name: "skill-a", Description: "d1", Procedure: "v2-procedure"},
		{Name: "skill-b", Description: "d2", Procedure: "v2-b"},
	}
	locked := map[string]string{
		"skill-a": DigestSkill("skill-a", "d1", "v1-procedure"),
		"skill-b": DigestSkill("skill-b", "d2", "v1-b"),
	}
	current := map[string]string{
		"skill-a": DigestSkill("skill-a", "d1", "local-custom-edit"),
		"skill-b": locked["skill-b"],
	}
	res := CheckPackUpdate(locked, current, upstream)
	if res.SafeToUpdate {
		t.Fatalf("expected SafeToUpdate=false when skill-a was locally modified")
	}
	if len(res.ModifiedSkills) != 1 || res.ModifiedSkills[0] != "skill-a" {
		t.Fatalf("unexpected modified skills: %v", res.ModifiedSkills)
	}
	if len(res.UpdatedSkills) != 1 || res.UpdatedSkills[0] != "skill-b" {
		t.Fatalf("unexpected updated skills: %v", res.UpdatedSkills)
	}
}

func TestParseGrokBotZipAndRejectZipSlip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range map[string]string{
		"my-grok-bot/agent.json":            `{"name":"Grok Architect","nickname":"grok_arch","role":"Systems Architect","capabilities":["architecture"]}`,
		"my-grok-bot/SOUL.md":               "Be precise and verify invariants.",
		"my-grok-bot/skills/audit/SKILL.md": "---\nname: audit-core\ndescription: Audita contratos.\n---\n1. Cheque bordas.",
	} {
		f, _ := zw.Create(name)
		_, _ = f.Write([]byte(content))
	}
	_ = zw.Close()

	got, err := ParseGrokBotZip(buf.Bytes())
	if err != nil {
		t.Fatalf("ParseGrokBotZip error: %v", err)
	}
	if got.Name != "Grok Architect" || got.Nickname != "grok_arch" || len(got.Skills) != 1 || got.Skills[0].Name != "audit-core" {
		t.Fatalf("unexpected parsed grok bot: %+v", got)
	}
	if !strings.Contains(got.Instructions, "verify invariants") {
		t.Fatalf("missing SOUL.md instructions: %q", got.Instructions)
	}

	// Zip-slip attempt must be rejected
	var bad bytes.Buffer
	bw := zip.NewWriter(&bad)
	f, _ := bw.Create("../../etc/passwd")
	_, _ = f.Write([]byte("nope"))
	_ = bw.Close()
	if _, err := ParseGrokBotZip(bad.Bytes()); err == nil {
		t.Fatalf("expected zip-slip path to fail")
	}
}

func TestExportAndImportInstanceZipIntegrity(t *testing.T) {
	bundle := InstanceBundle{
		SourceWorkspace: "ws_test",
		IncludeHistory:  true,
		Bots:            []map[string]any{{"id": "bot_1", "name": "Alpha", "nickname": "alpha"}},
		Messages:        []map[string]any{{"id": "msg_1", "content": "Histórico preservado"}},
		PluginsMetadata: []map[string]any{{"id": "plug_1", "name": "GitHub", "secret": "redacted"}},
	}
	zipBytes, err := ExportInstanceZip(bundle)
	if err != nil {
		t.Fatalf("ExportInstanceZip error: %v", err)
	}
	restored, err := ImportInstanceZip(zipBytes)
	if err != nil {
		t.Fatalf("ImportInstanceZip error: %v", err)
	}
	if len(restored.Bots) != 1 || len(restored.Messages) != 1 {
		t.Fatalf("unexpected restored bundle: %+v", restored)
	}

	// Tamper with bundle.json inside the archive without updating manifest.json
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	var tamperedBuf bytes.Buffer
	tzw := zip.NewWriter(&tamperedBuf)
	for _, f := range zr.File {
		rc, _ := f.Open()
		raw := make([]byte, f.UncompressedSize64)
		_, _ = rc.Read(raw)
		_ = rc.Close()
		if f.Name == "bundle.json" {
			raw = bytes.ReplaceAll(raw, []byte("Histórico preservado"), []byte("Histórico adulterado"))
		}
		fw, _ := tzw.Create(f.Name)
		_, _ = fw.Write(raw)
	}
	_ = tzw.Close()
	if _, err := ImportInstanceZip(tamperedBuf.Bytes()); err == nil {
		t.Fatalf("expected checksum mismatch after tampering")
	}
}
