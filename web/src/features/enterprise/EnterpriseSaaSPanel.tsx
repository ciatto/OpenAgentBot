import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useEffect, useState } from "react";
import {
	evalKnowledge,
	getAIRoutingPolicy,
	getKnowledgeNeuralStatus,
	getOpsOverview,
	indexKnowledgeNeural,
	listKnowledgeDocs,
	listKnowledgeVersions,
	previewAIRoute,
	restoreKnowledgeVersion,
	saveAIRoutingPolicy,
	saveKnowledgeDoc,
	searchKnowledge,
	searchKnowledgeNeural,
	verifyOpsAudit,
} from "../../api";
import type {
	AIRoutingPolicy,
	Bot,
	KnowledgeDoc,
	KnowledgeHistoricalVersion,
	OpsOverview,
	RouteDecision,
} from "../../types";
import { TrainingDatasetsPanel } from "./TrainingDatasetsPanel";

export type EnterpriseTab = "saas" | "router" | "rag" | "training" | "ops";

export function EnterpriseSaaSPanel({
	bots = [],
	initialTab = "saas",
	initialPolicy,
	initialDocs,
	initialOverview,
}: {
	bots?: Bot[];
	initialTab?: EnterpriseTab;
	initialPolicy?: AIRoutingPolicy;
	initialDocs?: KnowledgeDoc[];
	initialOverview?: OpsOverview;
}) {
	const [tab, setTab] = useState<EnterpriseTab>(initialTab);
	const [policy, setPolicy] = useState<AIRoutingPolicy>(
		initialPolicy ?? { strategy: "balanced", max_cost_per_turn_usd: 0.25 },
	);
	const [preview, setPreview] = useState<RouteDecision | null>(null);
	const [docs, setDocs] = useState<KnowledgeDoc[]>(initialDocs ?? []);
	const [editingDoc, setEditingDoc] = useState<KnowledgeDoc | null>(null);
	const [docBotId, setDocBotId] = useState("");
	const [searchBotId, setSearchBotId] = useState("");
	const [knowledgeSearchMode, setKnowledgeSearchMode] = useState<
		"lexical" | "hybrid_local"
	>("hybrid_local");
	const [neuralStatus, setNeuralStatus] = useState<{
		configured: boolean;
		model: string;
	} | null>(null);
	const [neuralNotice, setNeuralNotice] = useState("");
	const [neuralBusy, setNeuralBusy] = useState(false);
	const [neuralTarget, setNeuralTarget] = useState<{
		id: string;
		revision: number;
	} | null>(null);
	useEffect(() => {
		if (tab !== "rag") return;
		let active = true;
		getKnowledgeNeuralStatus()
			.then((v) => {
				if (active) setNeuralStatus(v);
			})
			.catch(() => {
				if (active) setNeuralStatus(null);
			});
		return () => {
			active = false;
		};
	}, [tab]);
	const [restoreTarget, setRestoreTarget] = useState<{
		id: string;
		revision: number;
	} | null>(null);
	const [historyDoc, setHistoryDoc] = useState("");
	const [history, setHistory] = useState<KnowledgeHistoricalVersion[]>([]);
	const [savingDoc, setSavingDoc] = useState(false);
	const [overview, setOverview] = useState<OpsOverview | null>(
		initialOverview ?? null,
	);
	const [auditDigest, setAuditDigest] = useState("");

	// Form states
	const [docTitle, setDocTitle] = useState("");
	const [docContent, setDocContent] = useState("");
	const [docCollection, setDocCollection] = useState("runbooks");
	const [ragQuery, setRagQuery] = useState("");
	const [ragHits, setRagHits] = useState<
		Array<{
			id: string;
			title: string;
			snippet: string;
			score: number;
			match_type?: "lexical" | "fuzzy_local" | "neural";
		}>
	>([]);
	const [ragEvalResult, setRagEvalResult] = useState("");
	const [notice, setNotice] = useState("");
	const [error, setError] = useState("");

	const loadAll = async () => {
		try {
			const [polRes, dRes, oRes] = await Promise.all([
				getAIRoutingPolicy(),
				listKnowledgeDocs(),
				getOpsOverview(),
			]);
			setPolicy(
				polRes.policy || { strategy: "balanced", max_cost_per_turn_usd: 0.25 },
			);
			setDocs(dRes.docs || []);
			setOverview(oRes);
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Erro ao carregar painel Enterprise.",
			);
		}
	};

	useEffect(() => {
		void loadAll();
	}, []);

	return (
		<div className="v2-page">
			<div className="v2-page-inner">
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						flexWrap: "wrap",
						gap: 10,
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>Enterprise</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							Instalação própria, Smart AI Router, Data Global RAG,
							Governança Ciatto Ops.
						</p>
					</div>
					<div className="v2-enterprise-tabs" aria-label="Seções Enterprise">
						{(
							[
								["saas", "flow", "Self-hosted"],
								["router", "flow", "Smart AI Router"],
								["rag", "database", "Data Global RAG"],
								["training", "table", "Datasets de IA"],
								["ops", "shield", "Ciatto Ops"],
							] as const
						).map(([id, icon, label]) => (
							<button
								key={id}
								type="button"
								className={`v2-icon-btn ${tab === id ? "primary" : ""}`}
								aria-pressed={tab === id}
								onClick={() => setTab(id)}
							>
								<WorkspaceIcon name={icon} size={16} /> {label}
							</button>
						))}
					</div>
				</div>

				{error && <div className="v2-toast err">{error}</div>}
				{notice && <div className="v2-toast">{notice}</div>}

				{tab === "saas" && (
					<div className="v2-card">
						<strong>AgentBot self-hosted</strong>
						<p>Esta edição não exige assinatura nem saldo de créditos do AgentBot.</p>
						<p>Use sua própria infraestrutura e os provedores configurados. Cobranças dos provedores externos seguem seus próprios contratos.</p>
						<p>Hospedagem gerenciada, recargas e pagamentos do marketplace não estão disponíveis nesta distribuição.</p>
					</div>
				)}

				{tab === "router" && (
					<div className="v2-card" style={{ gap: 10 }}>
						<strong>
							<WorkspaceIcon name="flow" size={18} /> Smart AI Router
						</strong>
						<div style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
							<select
								className="v2-select"
								value={policy.strategy}
								onChange={(e) =>
									setPolicy({ ...policy, strategy: e.target.value })
								}
							>
								<option value="balanced">
									Balanced (Equilíbrio Custo/Qualidade)
								</option>
								<option value="lowest_cost">
									Lowest Cost (Economia Máxima)
								</option>
								<option value="highest_quality">
									Highest Quality (Raciocínio Profundo)
								</option>
								<option value="latency">Ultra Low Latency</option>
								<option value="enterprise_strict">
									Enterprise Strict Compliance
								</option>
							</select>
							<input
								type="number"
								step="0.01"
								className="v2-input"
								style={{ width: 140 }}
								value={policy.max_cost_per_turn_usd}
								onChange={(e) =>
									setPolicy({
										...policy,
										max_cost_per_turn_usd: Number(e.target.value) || 0.25,
									})
								}
							/>
							<button
								type="button"
								className="v2-icon-btn primary"
								onClick={async () => {
									await saveAIRoutingPolicy(policy);
									const dec = await previewAIRoute({
										complexity: "high",
										estimated_tokens: 2000,
										policy,
									});
									setPreview(dec);
								}}
							>
								Salvar & Simular Rota
							</button>
						</div>
						{preview && (
							<div className="v2-toast">
								<strong>Rota escolhida:</strong> {preview.selected.provider_id}{" "}
								/ {preview.selected.model_id} · Custo est.: $
								{preview.estimated_turn_usd.toFixed(6)} · {preview.reason}
							</div>
						)}
					</div>
				)}

				{tab === "rag" && (
					<div className="v2-card" style={{ gap: 10 }}>
						<strong>
							<WorkspaceIcon name="database" size={18} /> Data Global RAG (
							{docs.length} docs)
						</strong>
						<form
							onSubmit={async (e) => {
								e.preventDefault();
								if (!docTitle.trim() || !docContent.trim()) return;
								if (savingDoc) return;
								setSavingDoc(true);
								setError("");
								try {
									await saveKnowledgeDoc({
										id: editingDoc?.id,
										bot_id: docBotId,
										expected_revision: editingDoc?.revision,
										title: docTitle.trim(),
										content: docContent.trim(),
										collection: docCollection,
										tags: editingDoc?.tags || [docCollection],
									});
									setDocTitle("");
									setDocContent("");
									setEditingDoc(null);
									setDocBotId("");
									setHistoryDoc("");
									setHistory([]);
									await loadAll();
								} catch (e) {
									setError(
										e instanceof Error
											? e.message
											: "Erro ao salvar documento.",
									);
								} finally {
									setSavingDoc(false);
								}
							}}
							style={{ display: "flex", flexDirection: "column", gap: 6 }}
						>
							<div style={{ display: "flex", gap: 6 }}>
								<input
									className="v2-input"
									placeholder="Coleção (ex.: runbooks)"
									value={docCollection}
									onChange={(e) => setDocCollection(e.target.value)}
								/>
								<input
									className="v2-input"
									placeholder="Título do documento"
									value={docTitle}
									onChange={(e) => setDocTitle(e.target.value)}
								/>
							</div>
							<label>
								Escopo do conhecimento
								<select
									className="v2-input"
									value={docBotId}
									disabled={!!editingDoc || savingDoc}
									onChange={(e) => setDocBotId(e.target.value)}
								>
									<option value="">Compartilhado no workspace</option>
									{bots.map((b) => (
										<option key={b.id} value={b.id}>
											{b.name}
										</option>
									))}
								</select>
							</label>
							<textarea
								className="v2-textarea"
								rows={3}
								placeholder="Conteúdo técnico, políticas ou base documental…"
								value={docContent}
								onChange={(e) => setDocContent(e.target.value)}
							/>
							<button
								type="submit"
								className="v2-icon-btn primary"
								disabled={savingDoc}
							>
								{editingDoc ? "Salvar nova revisão" : "Indexar no Data Global"}
							</button>
							{editingDoc && (
								<button
									type="button"
									className="v2-icon-btn"
									onClick={() => {
										setEditingDoc(null);
										setDocBotId("");
										setDocTitle("");
										setDocContent("");
									}}
								>
									Cancelar edição
								</button>
							)}
						</form>

						<div style={{ display: "flex", gap: 6 }}>
							<select
								className="v2-input"
								aria-label="Prévia de busca por agente"
								value={searchBotId}
								onChange={(e) => setSearchBotId(e.target.value)}
							>
								<option value="">Somente compartilhado</option>
								{bots.map((b) => (
									<option key={b.id} value={b.id}>
										{b.name}
									</option>
								))}
							</select>
							<select
								className="v2-input"
								aria-label="Modo de recuperação documental"
								value={knowledgeSearchMode}
								onChange={(e) =>
									setKnowledgeSearchMode(
										e.target.value === "lexical" ? "lexical" : "hybrid_local",
									)
								}
							>
								<option value="hybrid_local">
									Lexical + aproximação local
								</option>
								<option value="lexical">Somente lexical</option>
							</select>
							<input
								className="v2-input"
								placeholder="Buscar no Knowledge Hub…"
								value={ragQuery}
								onChange={(e) => setRagQuery(e.target.value)}
							/>
							<button
								type="button"
								className="v2-icon-btn"
								onClick={async () => {
									setError("");
									try {
										const res = await searchKnowledge(
											ragQuery,
											"",
											searchBotId,
											knowledgeSearchMode,
										);
										setRagHits(res.hits || []);
									} catch (e) {
										setRagHits([]);
										setError(
											e instanceof Error ? e.message : "Busca indisponível.",
										);
									}
								}}
							>
								Buscar RAG
							</button>
							<button
								type="button"
								className="v2-icon-btn"
								onClick={async () => {
									if (!docs.length) return;
									const r = await evalKnowledge([
										{ query: docs[0].title, expected_doc_id: docs[0].id },
									]);
									setRagEvalResult(`Recall=${r.recall} · MRR=${r.mrr}`);
								}}
							>
								Rodar Eval
							</button>
						</div>
						<div className="v2-diff" style={{ display: "grid", gap: 6 }}>
							<strong>Recuperação neural · Ciatto AI</strong>
							{neuralStatus?.configured ? (
								<>
									<span>
										Modelo configurado: {neuralStatus.model}. O envio ao Ciatto
										AI pode usar um provedor externo. Limites: 4 indexações e 20
										consultas por dia UTC.
									</span>
									<button
										type="button"
										className="v2-icon-btn"
										disabled={neuralBusy || !ragQuery.trim()}
										onClick={async () => {
											if (
												!window.confirm(
													"Enviar esta consulta ao Ciatto AI para gerar um embedding?",
												)
											)
												return;
											setNeuralBusy(true);
											setError("");
											setNeuralNotice("");
											try {
												const res = await searchKnowledgeNeural(
													ragQuery,
													searchBotId,
												);
												setRagHits(res.hits || []);
												setNeuralNotice("Busca neural concluída.");
											} catch (e) {
												setRagHits([]);
												setError(
													e instanceof Error
														? e.message
														: "Busca neural indisponível.",
												);
											} finally {
												setNeuralBusy(false);
											}
										}}
									>
										Consultar por similaridade neural
									</button>
								</>
							) : (
								<span>
									Desativada até a configuração e autorização do modelo de
									embeddings. A busca local continua disponível.
								</span>
							)}
							{neuralNotice && <span role="status">{neuralNotice}</span>}
						</div>
						{docs.map((doc) => (
							<div
								key={doc.id}
								className="v2-diff"
								style={{ display: "grid", gap: 6 }}
							>
								<strong>
									{doc.title} · Revisão {doc.revision || 1}
								</strong>
								<span>
									{doc.collection} ·{" "}
									{doc.bot_id
										? bots.find((b) => b.id === doc.bot_id)?.name || doc.bot_id
										: "Compartilhado"}
								</span>
								<div style={{ display: "flex", gap: 6, flexWrap: "wrap" }}>
									{neuralStatus?.configured && (
										<button
											type="button"
											className="v2-icon-btn"
											disabled={neuralBusy}
											onClick={() =>
												setNeuralTarget({
													id: doc.id,
													revision: doc.revision || 1,
												})
											}
										>
											Indexar embeddings
										</button>
									)}
									<button
										type="button"
										className="v2-icon-btn"
										onClick={() => {
											setEditingDoc(doc);
											setDocBotId(doc.bot_id || "");
											setDocTitle(doc.title);
											setDocContent(doc.content);
											setDocCollection(doc.collection);
										}}
									>
										Editar documento
									</button>
									<button
										type="button"
										className="v2-icon-btn"
										onClick={async () => {
											setError("");
											setHistoryDoc("");
											setHistory([]);
											try {
												const res = await listKnowledgeVersions(doc.id);
												setHistoryDoc(doc.id);
												setHistory(res.versions || []);
											} catch (e) {
												setError(
													e instanceof Error
														? e.message
														: "Histórico indisponível.",
												);
											}
										}}
									>
										Histórico de versões
									</button>
								</div>
								{neuralTarget?.id === doc.id && (
									<div style={{ display: "grid", gap: 6 }}>
										<span>
											Enviar o conteúdo da revisão {neuralTarget.revision} ao
											Ciatto AI para gerar embeddings? Não envie segredos ou
											dados sem autorização.
										</span>
										<button
											type="button"
											disabled={neuralBusy}
											onClick={async () => {
												setNeuralBusy(true);
												setError("");
												setNeuralNotice("");
												try {
													const res = await indexKnowledgeNeural(
														doc.id,
														neuralTarget.revision,
													);
													setNeuralNotice(
														"Indexação concluída: " + res.chunks + " trechos.",
													);
													setNeuralTarget(null);
												} catch (e) {
													setError(
														e instanceof Error
															? e.message
															: "Indexação indisponível.",
													);
												} finally {
													setNeuralBusy(false);
												}
											}}
										>
											Confirmar envio e indexação
										</button>
										<button
											type="button"
											disabled={neuralBusy}
											onClick={() => setNeuralTarget(null)}
										>
											Cancelar
										</button>
									</div>
								)}
								{historyDoc === doc.id && (
									<div style={{ display: "grid", gap: 6 }}>
										{history.length === 0 && (
											<span>Nenhuma revisão anterior disponível.</span>
										)}
										{history.map((v) => (
											<details key={v.revision}>
												<summary>
													Revisão {v.revision} · {v.title}
												</summary>
												<pre
													style={{
														whiteSpace: "pre-wrap",
														overflowWrap: "anywhere",
														maxHeight: 300,
														overflow: "auto",
													}}
												>
													{v.content}
												</pre>
												{restoreTarget?.id === doc.id &&
												restoreTarget.revision === v.revision ? (
													<div style={{ display: "grid", gap: 4 }}>
														<span>
															Restaurar como uma nova revisão? O conteúdo atual
															continuará no histórico.
														</span>
														<button
															type="button"
															disabled={savingDoc}
															onClick={async () => {
																if (savingDoc) return;
																setSavingDoc(true);
																setError("");
																try {
																	await restoreKnowledgeVersion(
																		doc.id,
																		doc.revision || 1,
																		v.revision,
																	);
																	setRestoreTarget(null);
																	setHistoryDoc("");
																	setHistory([]);
																	setEditingDoc(null);
																	setDocTitle("");
																	setDocContent("");
																	setDocBotId("");
																	await loadAll();
																} catch (e) {
																	setError(
																		e instanceof Error
																			? e.message
																			: "Falha na restauração.",
																	);
																} finally {
																	setSavingDoc(false);
																}
															}}
														>
															Confirmar restauração
														</button>
														<button
															type="button"
															onClick={() => setRestoreTarget(null)}
														>
															Cancelar
														</button>
													</div>
												) : (
													<button
														type="button"
														className="v2-icon-btn"
														onClick={() =>
															setRestoreTarget({
																id: doc.id,
																revision: v.revision,
															})
														}
													>
														Restaurar esta versão
													</button>
												)}
											</details>
										))}
									</div>
								)}
							</div>
						))}
						{ragEvalResult && (
							<div className="v2-badge ok">{ragEvalResult}</div>
						)}
						{ragHits.map((h) => (
							<div key={h.id} className="v2-diff" style={{ fontSize: 12 }}>
								<strong>{h.title}</strong> (
								{h.match_type === "neural"
									? "similaridade neural"
									: h.match_type === "fuzzy_local"
										? "aproximado local"
										: "lexical"}{" "}
								· score {h.score.toFixed(3)}) — {h.snippet}
							</div>
						))}
					</div>
				)}

				{tab === "training" && <TrainingDatasetsPanel />}

				{tab === "ops" && (
					<div className="v2-card" style={{ gap: 10 }}>
						<strong>
							<WorkspaceIcon name="shield" size={18} /> Ciatto Ops — governança
							e auditoria
						</strong>
						{overview && (
							<div style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
								<span className="v2-badge">Bots: {overview.bots_count}</span>
								<span className="v2-badge">
									Hosts Remotos: {overview.hosts_count}
								</span>
								<span className="v2-badge">
									Runners: {overview.runners_count}
								</span>
								<span className="v2-badge">
									Workflows: {overview.workflows_count}
								</span>
								<span className="v2-badge">
									RAG Docs: {overview.knowledge_docs_count}
								</span>
								<span className="v2-badge">
									Audit Logs: {overview.audit_entries_count}
								</span>
							</div>
						)}
						<button
							type="button"
							className="v2-icon-btn primary"
							style={{ width: "fit-content" }}
							onClick={async () => {
								const res = await verifyOpsAudit();
								setAuditDigest(
									`Cadeia íntegra (${res.total_entries} registros): ${res.chain_digest.slice(0, 24)}…`,
								);
							}}
						>
							Verificar Cadeia SHA-256 de Auditoria
						</button>
						{auditDigest && <div className="v2-toast">{auditDigest}</div>}
					</div>
				)}
			</div>
		</div>
	);
}
