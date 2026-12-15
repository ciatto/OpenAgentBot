import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { RichArtifactCard } from "../src/features/chat/RichArtifactCard";
import { SideAskDrawer } from "../src/features/chat/SideAskDrawer";
import { isRTLLocale, SUPPORTED_LOCALES, t } from "../src/features/i18n/i18n";
import { SettingsPanel } from "../src/features/settings/SettingsPanel";
import { TablesPane } from "../src/features/sidepanel/TablesPane";
import { VoiceModal } from "../src/features/voice/VoiceModal";

describe("v3 Stage 5 i18n RTL, Voice, Side-Ask, Tables, Rich Artifacts & Hygiene UI", () => {
	test("supports all 15 locales and marks Arabic & Hebrew as RTL", () => {
		expect(SUPPORTED_LOCALES.length).toBe(15);
		expect(isRTLLocale("ar-SA")).toBe(true);
		expect(isRTLLocale("he-IL")).toBe(true);
		expect(isRTLLocale("pt-BR")).toBe(false);
		expect(t("en-US", "voice.open")).toBe("Live Voice");
		expect(t("ar-SA", "voice.open")).toBe("صوت مباشر");
	});

	test("renders TablesPane, VoiceModal, SideAskDrawer, RichArtifactCard & SettingsPanel", () => {
		const tablesHtml = renderToStaticMarkup(
			<TablesPane
				initialTables={[
					{
						id: "tbl_1",
						name: "Orçamento Cloud",
						description: "",
						schema_json: [{ key: "item", label: "Item", type: "text" }],
						rows_json: [{ id: "r1", item: "Postgres Gerenciado" }],
						owner_bot_id: "ciatto",
						shared_with: [],
						revision: 2,
					},
				]}
			/>,
		);
		expect(tablesHtml).toContain("Orçamento Cloud");
		expect(tablesHtml).toContain("Postgres Gerenciado");
		expect(tablesHtml).toContain("CSV");

		const voiceHtml = renderToStaticMarkup(
			<VoiceModal open botId="ciatto" locale="pt-BR" onClose={() => {}} />,
		);
		expect(voiceHtml).toContain("Voz em Tempo Real");

		const sideAskHtml = renderToStaticMarkup(
			<SideAskDrawer
				open
				botId="ciatto"
				channelId="ciatto"
				onClose={() => {}}
			/>,
		);
		expect(sideAskHtml).toContain("Pergunta rápida");

		const artifactHtml = renderToStaticMarkup(
			<RichArtifactCard
				artifact={{
					kind: "html",
					title: "Mini Dashboard",
					content: "<p>KPI</p>",
				}}
			/>,
		);
		expect(artifactHtml).toContain('sandbox=""');
		expect(artifactHtml).toContain("Mini Dashboard");

		const settingsHtml = renderToStaticMarkup(
			<SettingsPanel
				settings={{
					autonomy_default: "autonomous",
					memory_review_interval: 20,
					default_provider_id: "codex",
					default_model_id: "gpt-5",
					theme: "dark",
					locale: "ar-SA",
					storage_quota_mb: 2048,
					retention_days: 90,
				}}
				providers={{ providers: [], models: {}, accounts: {} }}
				onSaved={() => {}}
			/>,
		);
		expect(settingsHtml).toContain("Idioma");
		expect(settingsHtml).toContain("RTL");
		expect(settingsHtml).toContain("Temas locais e armazenamento");
		expect(settingsHtml).toContain("Exportar diagnóstico");
	});
});
