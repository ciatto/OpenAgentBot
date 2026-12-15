import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import {
	validateGithubWriteEditor,
	WorkflowsPanel,
} from "../src/features/workflows/WorkflowsPanel";
import type { WorkflowEdge, WorkflowNode } from "../src/types";

const approval: WorkflowNode = {
	id: "approval_1",
	kind: "approval",
	label: "Owner approval",
	x: 40,
	y: 50,
	config: {},
};
const write: WorkflowNode = {
	id: "github_1",
	kind: "github",
	label: "Create issue",
	x: 160,
	y: 50,
	config: {
		action: "create_issue",
		repo: "same_as_trigger",
		plugin_id: "plugin_approved",
		title: "Regression report",
		body: "Verified investigation",
	},
};
const link: WorkflowEdge = {
	id: "edge_1",
	source: "approval_1",
	target: "github_1",
	condition: "always",
};

describe("GitHub write editor governance", () => {
	it("requires an approval directly before every write node", () => {
		expect(
			validateGithubWriteEditor([write], [], "github", "ciatto/ciatto-bot"),
		).toContain("aprovação");
		expect(
			validateGithubWriteEditor(
				[approval, write],
				[link],
				"manual",
				"ciatto/ciatto-bot",
			),
		).toContain("gatilho GitHub");
		expect(
			validateGithubWriteEditor([approval, write], [link], "github", ""),
		).toContain("repositórios permitidos");
		expect(
			validateGithubWriteEditor(
				[approval, write],
				[link],
				"github",
				"ciatto/ciatto-bot",
			),
		).toBe("");
		expect(
			validateGithubWriteEditor(
				[
					approval,
					{ ...write, config: { ...write.config, repo: "foreign/private" } },
				],
				[link],
				"github",
				"ciatto/ciatto-bot",
			),
		).toContain("lista de repositórios");
		expect(
			validateGithubWriteEditor(
				[approval, write],
				[{ ...link, condition: "on_error" }],
				"github",
				"ciatto/ciatto-bot",
			),
		).toContain("sem condição");
		expect(
			validateGithubWriteEditor(
				[approval, write],
				[link, { id: "edge_2", source: "approval_1", target: "other" }],
				"github",
				"ciatto/ciatto-bot",
			),
		).toContain("dedicada");
	});
	it("rejects incomplete write content and retains read-only workflows", () => {
		expect(
			validateGithubWriteEditor(
				[approval, { ...write, config: { ...write.config, title: "" } }],
				[link],
				"github",
				"ciatto/ciatto-bot",
			),
		).toContain("título");
		expect(
			validateGithubWriteEditor(
				[approval, { ...write, config: { ...write.config, plugin_id: "" } }],
				[link],
				"github",
				"ciatto/ciatto-bot",
			),
		).toContain("conector");
		expect(
			validateGithubWriteEditor(
				[
					approval,
					{
						...write,
						config: { ...write.config, action: "comment_pr", message: "" },
					},
				],
				[link],
				"github",
				"ciatto/ciatto-bot",
			),
		).toContain("comentário");
		expect(
			validateGithubWriteEditor(
				[{ ...write, config: { action: "get_issue" } }],
				[],
				"manual",
				"",
			),
		).toBe("");
	});
	it("renders issue and comment controls from the integrated workflow editor", () => {
		const workflow = {
			id: "wf_edit",
			name: "Owner-reviewed GitHub writes",
			description: "",
			bot_id: "ciatto",
			trigger_kind: "github",
			enabled: true,
			current_version: 1,
			github_config: {
				events: ["pull_request"],
				repositories: ["ciatto/ciatto-bot"],
			},
			nodes: [write, approval],
			edges: [link],
			trigger_config: {},
			created_at: "2026-11-25T00:00:00Z",
			updated_at: "2026-11-25T00:00:00Z",
		};
		const html = renderToStaticMarkup(
			<WorkflowsPanel
				bots={[]}
				initialWorkflows={[workflow]}
				initialRuns={[]}
			/>,
		);
		expect(html).toContain("Comentar em pull request (aprovação obrigatória)");
		expect(html).toContain("Criar issue (aprovação obrigatória)");
		expect(html).toContain("Título da issue");
		expect(html).toContain("Descrição da issue");
		expect(html).toContain("Regression report");
	});
});
