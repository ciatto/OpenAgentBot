import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MessageCard } from "../src/features/chat/MessageCard";
import { QueueBar } from "../src/features/chat/QueueBar";
import { ProvidersPanel } from "../src/features/providers/ProvidersPanel";
import { FilesPane } from "../src/features/sidepanel/FilesPane";
import { SidePanel } from "../src/features/sidepanel/SidePanel";
import { parseCustomTheme } from "../src/features/themes/theme";
import type { ProviderCatalog } from "../src/types";

describe("OpenBot Parity v2 Workspace UI", () => {
	test("ProvidersPanel renders binary detections, 1-click Codex install, and account list", () => {
		const catalog: ProviderCatalog = {
			mode: "local",
			detections: [
				{
					provider_id: "codex",
					name: "Codex CLI",
					installed: false,
					logged_in: false,
				},
				{
					provider_id: "antigravity",
					name: "Antigravity CLI",
					installed: true,
					binary_path: "/Users/test/.gemini/bin/agy",
					version: "1.5.17",
					logged_in: true,
				},
			],
			accounts: [
				{
					provider_id: "antigravity",
					id: "default",
					label: "Gemini Antigravity Padrão",
					email: "user@example.test",
					auth_method: "oauth",
					has_api_key: false,
					status: "ready",
					priority: 0,
					enabled: true,
				},
			],
			models: {
				antigravity: [
					{
						id: "gemini-3.8-flash-high",
						name: "Gemini 3.8 Flash High",
						provider_id: "antigravity",
					},
				],
			},
		};

		const html = renderToStaticMarkup(
			<ProvidersPanel catalog={catalog} onRefresh={async () => {}} />,
		);
		expect(html).toContain("Instalar Codex CLI");
		expect(html).toContain("1.5.17");
		expect(html).toContain("Gemini Antigravity Padrão");
		expect(html).toContain("user@example.test");
		expect(html).toContain("OpenAI Compatível");
	});

	test("QueueBar renders queued and paused items with Steer and Pause/Resume controls", () => {
		const html = renderToStaticMarkup(
			<QueueBar
				items={[
					{
						id: "q1",
						channel_id: "ciatto",
						thread_id: "main",
						bot_id: "ciatto",
						sender_id: "u1",
						content: "Executar build final depois",
						position: 1,
						status: "queued",
						created_at: "2026-11-25T12:00:00Z",
					},
					{
						id: "q2",
						channel_id: "ciatto",
						thread_id: "main",
						bot_id: "ciatto",
						sender_id: "u1",
						content: "Revisar changelog",
						position: 2,
						status: "paused",
						created_at: "2026-11-25T12:01:00Z",
					},
				]}
				onAction={() => {}}
				onDelete={() => {}}
			/>,
		);
		expect(html).toContain("Fila de envio (2)");
		expect(html).toContain("Executar build final depois");
		expect(html).toContain("Direcionar");
		expect(html).toContain("Pausar");
		expect(html).toContain("Retomar");
	});

	test("MessageCard renders collapsible thinking, tool call cards, failover badge, and skill suggestion", () => {
		const html = renderToStaticMarkup(
			<MessageCard
				message={{
					seq: 12,
					id: "msg_1",
					channel_id: "ciatto",
					thread_id: "main",
					sender_id: "ciatto",
					sender_name: "Ciatto",
					role: "bot",
					content: "Concluí a verificação com sucesso.",
					thinking: "Analisando dependências de build antes de rodar testes.",
					tool_calls: [
						{
							id: "tc_1",
							name: "read_file",
							status: "completed",
							arguments: '{"path":"go.mod"}',
							result: "module github.com/ciatto/ciatto-bot",
						},
					],
					reactions: [{ emoji: "👍", users: ["usr_local_operator"] }],
					pinned: true,
					metadata: {
						failover_from: { provider_id: "codex", reason: "rate_limit" },
						skill_suggestion: {
							name: "release-check",
							description: "Verifica build Go e React no Postgres 18",
							procedure: "bash scripts/check-release.sh",
						},
					},
					status: "complete",
					task_id: "task_1",
					at: "2026-11-25T12:00:00Z",
				}}
				onSaveSkill={() => {}}
			/>,
		);
		expect(html).toContain("Pensamento");
		expect(html).toContain("read_file");
		expect(html).toContain("Failover de codex");
		expect(html).toContain("Sugestão de Skill: release-check");
		expect(html).toContain("Salvar Skill");
		expect(html).toContain("📌 fixada");
	});

	test("FilesPane and SidePanel render entries, file preview, and all 6 tabs", () => {
		const filesHtml = renderToStaticMarkup(
			<FilesPane
				botId="ciatto"
				initialEntries={[
					{
						name: "AGENTS.md",
						path: "AGENTS.md",
						is_dir: false,
						size: 512,
						modified: "2026-11-25T12:00:00Z",
					},
					{
						name: "src",
						path: "src",
						is_dir: true,
						size: 0,
						modified: "2026-11-25T12:00:00Z",
					},
				]}
				initialPreview={{
					path: "AGENTS.md",
					name: "AGENTS.md",
					size: 512,
					mime_type: "text/markdown",
					content: "# Agente Coordenador",
				}}
			/>,
		);
		expect(filesHtml).toContain("AGENTS.md");
		expect(filesHtml).toContain("# Agente Coordenador");

		const panelHtml = renderToStaticMarkup(
			<SidePanel
				open
				activeTab="files"
				onSelectTab={() => {}}
				onClose={() => {}}
				channelId="ciatto"
				bot={{
					id: "ciatto",
					name: "Ciatto",
					nickname: "ciatto",
					role: "Coordenador",
					instructions: "",
					memory: "",
					status: "active",
					revision: 1,
					personality: [],
					capabilities: [],
					responsibilities: [],
				}}
				threads={[]}
				activeThreadId="main"
				memoryItems={[]}
				messages={[]}
				approvals={[]}
				usage={{}}
				initialFiles={[
					{
						name: "README.md",
						path: "README.md",
						is_dir: false,
						size: 120,
						modified: "2026-11-25T12:00:00Z",
					},
				]}
				onSelectThread={() => {}}
				onCreateThread={async () => {}}
				onArchiveThread={async () => {}}
				onApprovalAction={async () => {}}
			/>,
		);
		expect(panelHtml).toContain("Arquivos");
		expect(panelHtml).toContain("Git");
		expect(panelHtml).toContain("Threads");
		expect(panelHtml).toContain("Memória");
		expect(panelHtml).toContain("HQ");
		expect(panelHtml).toContain("Browser");
		expect(panelHtml).toContain("README.md");
	});

	test("parseCustomTheme validates JSON palettes and rejects unsafe CSS values", () => {
		const valid = parseCustomTheme(
			'{"base":"light","--v2-accent":"#10b981","--bad":"url(javascript:alert(1))"}',
		);
		expect(valid.valid).toBe(true);
		expect(valid.base).toBe("light");
		expect(valid.vars["--v2-accent"]).toBe("#10b981");
		expect(valid.vars["--bad"]).toBeUndefined();

		const invalid = parseCustomTheme("{broken json");
		expect(invalid.valid).toBe(false);
	});
});
