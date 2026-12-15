import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { WorkflowsPanel } from "../src/features/workflows/WorkflowsPanel";
import type { WorkflowRun } from "../src/types";

const workflow = {
	id: "wf_review",
	name: "GitHub review",
	description: "",
	bot_id: "ciatto",
	trigger_kind: "github",
	enabled: true,
	current_version: 1,
	github_config: {
		events: ["pull_request"],
		repositories: ["ciatto/ciatto-bot"],
	},
	nodes: [
		{ id: "tr", kind: "trigger", label: "Signed", x: 0, y: 0, config: {} },
	],
	edges: [],
	trigger_config: {},
	created_at: "2026-11-25T00:00:00Z",
	updated_at: "2026-11-25T00:00:00Z",
};

describe("workflow GitHub write approval", () => {
	it("shows the exact operation, repo, body and hash instead of blind approval", () => {
		const run: WorkflowRun = {
			id: "wfrun_1",
			workflow_id: "wf_review",
			status: "awaiting_approval",
			trigger_source: "github:pull_request",
			node_states: [],
			output_text: "",
			pending_node_id: "apv",
			started_at: "2026-11-25T00:00:00Z",
			github_write_review: {
				action: "comment_pr",
				repository: "ciatto/ciatto-bot",
				target_number: 71,
				body: "Reviewed & safe <script>unsafe()</script>",
				request_hash: "a".repeat(64),
				workflow_version: 1,
			},
		};
		const html = renderToStaticMarkup(
			<WorkflowsPanel
				bots={[]}
				initialWorkflows={[workflow]}
				initialRuns={[run]}
			/>,
		);
		expect(html).toContain("Operação GitHub com alteração externa");
		expect(html).toContain("Comentar no PR");
		expect(html).toContain("ciatto/ciatto-bot");
		expect(html).toContain("#71");
		expect(html).toContain("Reviewed &amp; safe");
		expect(html).not.toContain("<script>unsafe()");
		expect(html).toContain("a".repeat(64));
		expect(html).toContain("Aprovar Etapa");
	});
});
