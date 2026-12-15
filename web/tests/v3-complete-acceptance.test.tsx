import { describe, expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { EnterpriseSaaSPanel } from "../src/features/enterprise/EnterpriseSaaSPanel";
import { TrainingDatasetsPanel } from "../src/features/enterprise/TrainingDatasetsPanel";
import { AppRail } from "../src/features/shell/AppRail";

describe("v3 Stage 6 Enterprise SaaS, Smart Router, RAG, Governance & Ops Acceptance UI", () => {
	test("AppRail identifies the active Enterprise route in the compact navigation", () => {
		const html = renderToStaticMarkup(
			<AppRail
				activeView="enterprise"
				onSelectView={() => {}}
				onOpenCommandPalette={() => {}}
				themeMode="dark"
				onToggleTheme={() => {}}
				runtimeMode="hybrid"
			/>,
		);
		expect(html).toContain('aria-label="Mais opções — Enterprise"');
		expect(html).toContain("Loja");
		expect(html).toContain("Fluxos");
		expect(html).not.toContain('title="Runners"');
		expect(html).toContain('aria-expanded="false"');
	});

	test("Training datasets UI provides explicit owner review, versioning and controlled JSONL export", () => {
		const html = renderToStaticMarkup(
			<TrainingDatasetsPanel
				initialDatasets={[
					{
						id: "ds-review",
						name: "support-review",
						version: 3,
						format: "ciatto-ai-v1",
						sha256: "a".repeat(64),
						example_count: 1,
						byte_size: 300,
						review_complete: true,
						created_by: "owner",
						created_at: "2026-11-25T00:00:00Z",
					},
				]}
			/>,
		);
		expect(html).toContain("Aprovação explícita");
		expect(html).toContain("Resultado verificado");
		expect(html).toContain("Referência da revisão humana");
		expect(html).toContain("Exportar JSONL");
		expect(html).toContain("SHA-256");
		expect(html).toContain("a".repeat(64));
		expect(html).toContain("support-review");
		expect(html).toContain('value="support"');
		expect(html).toContain("não treina modelos");
		expect(html).toContain("Treinar no MLX");
		expect(html).toContain("Treinamentos privados");
		expect(html).toContain("Bot alvo do próximo treinamento");
		expect(html).toContain("Adapters promovidos");
		expect(html).toContain("Nenhum runner MLX privado");
	});

	test("EnterpriseSaaSPanel renders SaaS, Router, RAG & Ops views cleanly", () => {
		const saasHtml = renderToStaticMarkup(<EnterpriseSaaSPanel initialTab="saas" />);
		expect(saasHtml).toContain("AgentBot self-hosted");
		expect(saasHtml).not.toContain("Recarregar 50.000");
		expect(saasHtml).not.toContain("Provisionar Cloud");
		expect(saasHtml).not.toContain("Assinar ");

		const routerHtml = renderToStaticMarkup(
			<EnterpriseSaaSPanel
				initialTab="router"
				initialPolicy={{
					strategy: "enterprise_strict",
					max_cost_per_turn_usd: 0.25,
				}}
			/>,
		);
		expect(routerHtml).toContain("Smart AI Router");
		expect(routerHtml).toContain("Enterprise Strict Compliance");

		const ragHtml = renderToStaticMarkup(
			<EnterpriseSaaSPanel
				initialTab="rag"
				initialDocs={[
					{
						id: "k1",
						collection: "sre",
						title: "Postgres Runbook",
						content: "pg_rewind",
						tags: ["sre"],
						eval_score: 1,
					},
				]}
			/>,
		);
		expect(ragHtml).toContain("Data Global RAG");
		expect(ragHtml).toContain("Rodar Eval");
		expect(ragHtml).toContain("Revisão 1");
		expect(ragHtml).toContain("Editar documento");
		expect(ragHtml).toContain("Histórico de versões");
		expect(ragHtml).toContain("Escopo do conhecimento");
		expect(ragHtml).toContain("Compartilhado no workspace");
		expect(ragHtml).toContain("Prévia de busca por agente");
		expect(ragHtml).toContain("Lexical + aproximação local");
		expect(ragHtml).toContain("Somente lexical");
		expect(ragHtml).toContain("Recuperação neural");
		expect(ragHtml).toContain("Desativada até a configuração");

		const opsHtml = renderToStaticMarkup(
			<EnterpriseSaaSPanel
				initialTab="ops"
				initialOverview={{
					bots_count: 12,
					hosts_count: 3,
					runners_count: 4,
					pending_approvals: 1,
					workflows_count: 8,
					knowledge_docs_count: 20,
					audit_entries_count: 120,
				}}
			/>,
		);
		expect(opsHtml).toContain("Cadeia SHA-256 de Auditoria");
		expect(opsHtml).toContain("Audit Logs: 120");
	});
});
