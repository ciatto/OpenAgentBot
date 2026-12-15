import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { ChannelsPanel } from "../src/features/channels/ChannelsPanel";
import { CRMPanel } from "../src/features/crm/CRMPanel";
import { BrowserPane } from "../src/features/sidepanel/BrowserPane";
import { DesktopPane } from "../src/features/sidepanel/DesktopPane";
import { SidePanel } from "../src/features/sidepanel/SidePanel";
import { WorkflowsPanel } from "../src/features/workflows/WorkflowsPanel";

describe("OpenBot Parity Phases 4-7 UI", () => {
	test("BrowserPane renders Live View screenshot and encrypted Credential Vault entries", () => {
		const html = renderToStaticMarkup(
			<BrowserPane
				botId="ciatto"
				initialStatus={{
					available: true,
					running: true,
					headed: false,
					url: "https://app.ciatto.test",
					title: "Painel Ciatto",
					width: 1280,
					height: 800,
				}}
				initialScreenshot={{
					data_base64: "AAA",
					mime_type: "image/jpeg",
					url: "https://app.ciatto.test",
					title: "Painel Ciatto",
					width: 1280,
					height: 800,
					headed: false,
				}}
				initialCredentials={[
					{
						id: "cred_1",
						bot_id: "ciatto",
						domain: "app.ciatto.test",
						label: "Conta Admin",
						username: "admin@ciatto.test",
						has_totp: false,
						notes: "",
						created_at: "2026-11-25T12:00:00Z",
						updated_at: "2026-11-25T12:00:00Z",
					},
				]}
			/>,
		);
		expect(html).toContain("Painel Ciatto");
		expect(html).toContain("data:image/jpeg;base64,AAA");
		expect(html).toContain("Cofre de Credenciais (1)");
		expect(html).toContain("Conta Admin");
		expect(html).toContain("Preencher");
	});

	test("DesktopPane and SidePanel expose Computer Use tab and controls", () => {
		const cuHtml = renderToStaticMarkup(
			<DesktopPane
				initialStatus={{
					supported: true,
					platform: "darwin",
					screenshot_available: true,
					input_available: true,
					hint: "macOS screencapture + osascript",
				}}
			/>,
		);
		expect(cuHtml).toContain("Computador · darwin");
		expect(cuHtml).toContain("Capturar tela");
		expect(cuHtml).toContain("Abrir App");

		const spHtml = renderToStaticMarkup(
			<SidePanel
				open
				activeTab="desktop"
				onSelectTab={() => {}}
				onClose={() => {}}
				channelId="ciatto"
				threads={[]}
				activeThreadId="main"
				memoryItems={[]}
				messages={[]}
				approvals={[]}
				usage={{}}
				initialComputerStatus={{
					supported: true,
					platform: "darwin",
					screenshot_available: true,
					input_available: true,
				}}
				onSelectThread={() => {}}
				onCreateThread={async () => {}}
				onArchiveThread={async () => {}}
				onApprovalAction={async () => {}}
			/>,
		);
		expect(spHtml).toContain("Desktop");
		expect(spHtml).toContain("Computador · darwin");
	});

	test("WorkflowsPanel renders visual DAG nodes, SVG edges, .ics link, and run history", () => {
		const html = renderToStaticMarkup(
			<WorkflowsPanel
				bots={[
					{
						id: "ciatto",
						name: "Ciatto",
						nickname: "ciatto",
						role: "Lead",
						instructions: "",
						memory: "",
						status: "active",
						revision: 1,
						personality: [],
						capabilities: [],
						responsibilities: [],
					},
				]}
				initialWorkflows={[
					{
						id: "wf_1",
						name: "Triagem Automática",
						description: "",
						bot_id: "ciatto",
						enabled: true,
						trigger_kind: "webhook",
						nodes: [
							{ id: "n1", kind: "trigger", label: "Webhook", x: 20, y: 40 },
							{
								id: "n2",
								kind: "agent",
								label: "Classificador",
								x: 220,
								y: 40,
							},
						],
						edges: [
							{ id: "e1", source: "n1", target: "n2", condition: "always" },
						],
						created_at: "2026-11-25T12:00:00Z",
						updated_at: "2026-11-25T12:00:00Z",
					},
				]}
				initialRuns={[
					{
						id: "run_1",
						workflow_id: "wf_1",
						status: "succeeded",
						trigger_source: "manual",
						node_states: [],
						output_text: "Classificado com sucesso",
						started_at: "2026-11-25T12:01:00Z",
					},
				]}
			/>,
		);
		expect(html).toContain("Triagem Automática");
		expect(html).toContain("Classificador");
		expect(html).toContain("/api/calendar.ics");
		expect(html).toContain("<svg");
		expect(html).toContain("Classificado com sucesso");
	});

	test("ChannelsPanel and CRMPanel render all 4 messaging connectors and pipeline contacts", () => {
		const bots = [
			{
				id: "ciatto",
				name: "Ciatto",
				nickname: "ciatto",
				role: "Lead",
				instructions: "",
				memory: "",
				status: "active",
				revision: 1,
				personality: [],
				capabilities: [],
				responsibilities: [],
			},
		];
		const chHtml = renderToStaticMarkup(
			<ChannelsPanel
				bots={bots}
				initialChannels={[
					{
						id: "ext_1",
						platform: "whatsapp",
						label: "Suporte Oficial",
						bot_id: "ciatto",
						channel_id: "ciatto",
						enabled: true,
						has_secret: true,
						owner_external_id: "",
						allow_delegation: true,
						status: "active",
						webhook_url:
							"https://bot.ciatto.app/api/webhooks/channels/whatsapp/ext_1",
						created_at: "2026-11-25T12:00:00Z",
					},
				]}
			/>,
		);
		expect(chHtml).toContain("WhatsApp Cloud API");
		expect(chHtml).toContain("Telegram Bot");
		expect(chHtml).toContain("Discord Bot");
		expect(chHtml).toContain("Slack Events");
		expect(chHtml).toContain("Suporte Oficial");

		const crmHtml = renderToStaticMarkup(
			<CRMPanel
				bots={bots}
				initialContacts={[
					{
						id: "crm_1",
						name: "Marina Costa",
						email: "marina@acme.test",
						phone: "+55119999",
						company: "Acme Brasil",
						stage: "proposal",
						tags: ["enterprise"],
						external_handles: { whatsapp: "+55119999" },
						notes: "",
						owner_bot_id: "ciatto",
						created_at: "2026-11-25T12:00:00Z",
						updated_at: "2026-11-25T12:00:00Z",
					},
				]}
				initialInteractions={[
					{
						id: "ci_1",
						contact_id: "crm_1",
						channel: "whatsapp",
						direction: "inbound",
						summary: "Solicitou proposta comercial",
						sentiment: "positive",
						created_at: "2026-11-25T12:05:00Z",
					},
				]}
			/>,
		);
		expect(crmHtml).toContain("Marina Costa");
		expect(crmHtml).toContain("Acme Brasil");
		expect(crmHtml).toContain("proposal");
		expect(crmHtml).toContain("Solicitou proposta comercial");
	});
});
