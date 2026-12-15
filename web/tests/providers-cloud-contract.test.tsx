import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { ProvidersPanel } from "../src/features/providers/ProvidersPanel";

describe("Cloud-mode provider catalog contract", () => {
  const render = (catalog: unknown) => renderToStaticMarkup(
    <ProvidersPanel
      catalog={catalog as Parameters<typeof ProvidersPanel>[0]["catalog"]}
      onRefresh={async () => {}}
    />,
  );

  it("renders Contas when cloud has no local CLI manager (detections null)", () => {
    const html = render({mode:"cloud", detections:null, accounts:[], models:{}});
    expect(html).toContain("Contas e provedores");
    expect(html).toContain("Atualizar contas");
    expect(html).not.toContain("Instalar/Atualizar Isolado");
    expect(html).toContain("OpenAI Codex CLI");
    expect(html).not.toContain("Muse AI");
    expect(html).toContain("Não detectado");
  });

  it("survives missing or null accounts and models without corrupting the rest of the UI", () => {
    for (const catalog of [
      {mode:"cloud",detections:null,accounts:null,models:null},
      {mode:"cloud"},
      {mode:"cloud",detections:[],accounts:[],models:{codex:null}},
    ]) {
      const html = render(catalog);
      expect(html).toContain("Contas e provedores");
      expect(html).toContain("OpenAI Codex CLI");
      expect(html).not.toContain("Muse AI");
      expect(html).toContain("+ Adicionar conta");
    }
  });
});
