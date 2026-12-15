import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MarketplacePanel } from "../src/features/marketplace/MarketplacePanel";
import { SkillsPanel } from "../src/SkillsPanel";

describe("v3 Stage 1 Marketplace & Immutable Skill Revisions UI", () => {
	it("renders MarketplacePanel with tabs and filter buttons", () => {
		const html = renderToStaticMarkup(
			<MarketplacePanel
				bots={[
					{
						id: "bot_1",
						name: "Eng",
						nickname: "eng",
						role: "Dev",
						instructions: "",
						memory: "",
						status: "active",
						revision: 1,
						personality: [],
						capabilities: [],
						responsibilities: [],
					},
				]}
				skills={[]}
				onInstalled={async () => {}}
			/>,
		);
		expect(html).toContain("Marketplace");
		expect(html).toContain("Apps (MCP+Skills)");
		expect(html).toContain("Importar e exportar");
	});

	it("renders SkillsPanel with immutable revisions action button", () => {
		const html = renderToStaticMarkup(
			<SkillsPanel
				bots={[{ id: "bot_1", name: "Eng", nickname: "eng" }]}
				skills={[
					{
						id: "sk_1",
						bot_id: "bot_1",
						name: "code-review",
						description: "Review PRs",
						usage_count: 3,
						enabled: true,
					},
				]}
				onRefresh={async () => {}}
			/>,
		);
		expect(html).toContain("Revisões Imutáveis");
		expect(html).toContain("code-review");
	});
});
