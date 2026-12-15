import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { WorkflowsPanel } from "../src/features/workflows/WorkflowsPanel";

describe("v3 Stage 3 Advanced Workflows Panel UI", () => {
	it("preserves GitHub read configuration while displaying guarded write options", () => {
		const html = renderToStaticMarkup(
			<WorkflowsPanel
				bots={[
					{
						id: "ciatto",
						name: "Ciatto",
						nickname: "ciatto",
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
				initialWorkflows={[
					{
						id: "wf_read",
						name: "Signed GitHub Read",
						description: "",
						bot_id: "ciatto",
						trigger_kind: "github",
						enabled: true,
						current_version: 1,
						github_config: {
							events: ["issues"],
							repositories: ["ciatto/ciatto-bot"],
						},
						nodes: [
							{
								id: "github_1",
								kind: "github",
								label: "GitHub read",
								x: 40,
								y: 60,
								config: {
									action: "get_issue",
									repo: "same_as_trigger",
									plugin_id: "plugin_approved",
									issue_number: 71,
								},
							},
						],
						edges: [],
						trigger_config: {},
						created_at: "2026-11-25T00:00:00Z",
						updated_at: "2026-11-25T00:00:00Z",
					},
				]}
				initialRuns={[]}
			/>,
		);
		expect(html).toContain("Consultas e alterações GitHub");
		expect(html).toContain("conector Ciatto Ops");
		expect(html).toContain("Consultar issue");
		expect(html).toContain("same_as_trigger");
		expect(html).toContain("plugin_approved");
		expect(html).toContain(
			"O proprietário revisa repositório, conteúdo e hash",
		);
	});

	it("renders Undo/Redo, Version History, Quiet Rules, Folders & new node kinds", () => {
		const html = renderToStaticMarkup(
			<WorkflowsPanel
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
				initialWorkflows={[
					{
						id: "wf_1",
						name: "PR Flow",
						description: "",
						bot_id: "bot_1",
						enabled: true,
						trigger_kind: "github",
						current_version: 2,
						nodes: [
							{ id: "tr", kind: "trigger", label: "GH Event", x: 20, y: 40 },
							{ id: "apv", kind: "approval", label: "Gate", x: 200, y: 40 },
						],
						edges: [
							{ id: "e1", source: "tr", target: "apv", condition: "always" },
						],
						created_at: "",
						updated_at: "",
					},
				]}
				initialRuns={[
					{
						id: "run_1",
						workflow_id: "wf_1",
						status: "awaiting_approval",
						trigger_source: "github:pull_request",
						pending_node_id: "apv",
						node_states: [
							{
								node_id: "tr",
								kind: "trigger",
								label: "GH Event",
								status: "succeeded",
								duration_ms: 2,
							},
							{
								node_id: "apv",
								kind: "approval",
								label: "Gate",
								status: "awaiting_approval",
								duration_ms: 0,
							},
						],
						output_text: "",
						started_at: "",
					},
				]}
			/>,
		);
		expect(html).toContain("Desfazer");
		expect(html).toContain("Refazer");
		expect(html).toContain("Versões");
		expect(html).toContain("GitHub Issues / PRs");
		expect(html).toContain("Repositórios permitidos");
		expect(html).toContain("SHA-256 válida");
		expect(html).toContain("não publica comentários fictícios");
		expect(html).toContain("Aprovar Etapa");
		expect(html).toContain("+ loop");
		expect(html).toContain("+ approval");
		expect(html).toContain("+ model");
		expect(html).toContain("+ github");
	});
});
