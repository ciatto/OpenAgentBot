import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { ProvidersPanel } from "../src/features/providers/ProvidersPanel";
import { BrowserPane } from "../src/features/sidepanel/BrowserPane";
import { DesktopPane } from "../src/features/sidepanel/DesktopPane";

describe("v3 Stage 2 Providers, Advanced Browser & Granular Computer Use UI", () => {
	it("renders all 12 dedicated provider CLIs", () => {
		const html = renderToStaticMarkup(
			<ProvidersPanel
				catalog={{ mode: "local", detections: [], accounts: [], models: {} }}
				onRefresh={async () => {}}
			/>,
		);
		for (const cli of [
			"OpenAI Codex CLI",
			"Anthropic Claude Code",
			"Gemini (Antigravity CLI)",
			"Grok CLI (xAI)",
			"OpenCode CLI",
			"Cursor CLI",
			"Cline CLI",
			"Kimi Code CLI",
			"Devin CLI",
			"GitHub Copilot CLI",
			"Mistral Vibe CLI",
			"Hermes Agent CLI",
		]) {
			expect(html).toContain(cli);
		}
	});

	it("renders BrowserPane multi-tab, profile, recorder, and DesktopPane permissions", () => {
		const bHtml = renderToStaticMarkup(
			<BrowserPane
				botId="bot_1"
				initialStatus={{
					available: true,
					running: true,
					headed: false,
					width: 1280,
					height: 800,
				}}
			/>,
		);
		expect(bHtml).toContain("Suspender Ociosas");
		expect(bHtml).toContain("Gravar Ações");

		const dHtml = renderToStaticMarkup(
			<DesktopPane
				initialStatus={{
					supported: true,
					platform: "darwin",
					screenshot_available: true,
					input_available: true,
				}}
			/>,
		);
		expect(dHtml).toContain("Permissões Granulares Computer Use");
		expect(dHtml).toContain("Listar Janelas");
	});
});
