import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { WorkflowsPanel } from "../src/features/workflows/WorkflowsPanel";
import type { GithubWriteReceipt } from "../src/types";

describe("GitHub receipt ledger", () => {
	it("shows verified receipts and distinguishes uncertain writes", () => {
		const receipt: GithubWriteReceipt = {
			approval_run_id: "run_1",
			node_id: "gh",
			workflow_version: 1,
			action: "comment_pr",
			repository: "ciatto/ciatto-bot",
			target_number: 71,
			request_hash: "a".repeat(64),
			status: "succeeded",
			external_id: "74212",
			external_url:
				"https://github.com/ciatto/ciatto-bot/issues/71#issuecomment-74212",
			updated_at: "2026-11-26T00:00:00Z",
		};
		const html = renderToStaticMarkup(
			<WorkflowsPanel
				bots={[]}
				initialRuns={[]}
				initialReceipts={[
					receipt,
					{
						...receipt,
						approval_run_id: "run_2",
						status: "unknown",
						external_url: undefined,
					},
				]}
			/>,
		);
		expect(html).toContain("Recibos de operações GitHub");
		expect(html).toContain("Efeito externo verificado");
		expect(html).toContain("Resultado desconhecido");
		expect(html).toContain("Verificar efeito no GitHub");
		expect(html).toContain("Consultar e reconciliar recibo");
		expect(html).toContain(
			"https://github.com/ciatto/ciatto-bot/issues/71#issuecomment-74212",
		);
		expect(html).toContain("run_2");
	});
});
