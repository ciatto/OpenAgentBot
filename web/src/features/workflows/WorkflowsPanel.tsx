import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import {
	approveWorkflowRun,
	deleteWorkflow,
	listWorkflowFolders,
	listWorkflowRuns,
	listWorkflows,
	listWorkflowVersions,
	reconcileGithubWrite,
	restoreWorkflowVersion,
	resumeWorkflowRun,
	runWorkflow,
	saveWorkflow,
	saveWorkflowFolder,
} from "../../api";
import type {
	Bot,
	GithubWriteReceipt,
	WorkflowEdge,
	WorkflowFolder,
	WorkflowItem,
	WorkflowNode,
	WorkflowRun,
	WorkflowVersion,
} from "../../types";

function GithubReceiptReconcileForm({
	receipt,
	workflowId,
	onVerified,
}: {
	receipt: GithubWriteReceipt;
	workflowId: string;
	onVerified: (receipt: GithubWriteReceipt) => void;
}) {
	const [number, setNumber] = useState(String(receipt.target_number || ""));
	const [externalId, setExternalId] = useState("");
	const [page, setPage] = useState("1");
	const [checking, setChecking] = useState(false);
	const [error, setError] = useState("");
	const valid =
		/^[1-9][0-9]{0,9}$/.test(number) &&
		Number(number) <= 1000000000 &&
		/^[1-9][0-9]{0,19}$/.test(externalId) &&
		/^[1-9][0-9]{0,3}$/.test(page) &&
		Number(page) <= 1000;
	return (
		<details>
			<summary>Verificar efeito no GitHub</summary>
			<form
				style={{ display: "grid", gap: 6, paddingTop: 8 }}
				onSubmit={async (event) => {
					event.preventDefault();
					if (!valid || checking) return;
					setChecking(true);
					setError("");
					try {
						const result = await reconcileGithubWrite(workflowId, {
							approval_run_id: receipt.approval_run_id,
							node_id: receipt.node_id,
							request_hash: receipt.request_hash,
							issue_number: Number(number),
							external_id: externalId,
							page: Number(page),
						});
						onVerified(result);
					} catch (e) {
						setError(
							e instanceof Error
								? e.message
								: "Não foi possível verificar o efeito externo.",
						);
					} finally {
						setChecking(false);
					}
				}}
			>
				<span>
					Informe a issue ou o comentário já existente. A consulta verifica o
					conteúdo e a referência de correlação; não cria nem reenvia nada.
					Operações antigas sem referência não podem ser reconciliadas por este
					caminho.
				</span>
				<label>
					Número da issue ou PR
					<input
						className="v2-input"
						inputMode="numeric"
						value={number}
						readOnly={receipt.action === "comment_pr"}
						onChange={(e) => setNumber(e.target.value)}
						required
					/>
				</label>
				<label>
					ID numérico externo (não o número da issue)
					<input
						className="v2-input"
						inputMode="numeric"
						value={externalId}
						onChange={(e) => setExternalId(e.target.value)}
						required
					/>
				</label>
				{receipt.action === "comment_pr" && (
					<label>
						Página de comentários (10 por página)
						<input
							className="v2-input"
							inputMode="numeric"
							value={page}
							onChange={(e) => setPage(e.target.value)}
							required
						/>
					</label>
				)}
				{error && <span role="alert">{error}</span>}
				<button
					className="v2-mini-btn"
					disabled={!valid || checking}
					type="submit"
				>
					{checking ? "Verificando…" : "Consultar e reconciliar recibo"}
				</button>
			</form>
		</details>
	);
}

const DEFAULT_NODES: WorkflowNode[] = [
	{
		id: "trigger_1",
		kind: "trigger",
		label: "Entrada / Evento",
		x: 36,
		y: 80,
		config: {},
	},
	{
		id: "agent_1",
		kind: "agent",
		label: "Analisar com Agente",
		x: 280,
		y: 80,
		config: { prompt: "Resuma o payload: {{input}}" },
	},
	{
		id: "notify_1",
		kind: "notify",
		label: "Publicar no Chat",
		x: 540,
		y: 80,
		config: { message: "Resultado do workflow:\n{{nodes.agent_1}}" },
	},
];

const DEFAULT_EDGES: WorkflowEdge[] = [
	{ id: "edge_1", source: "trigger_1", target: "agent_1", condition: "always" },
	{
		id: "edge_2",
		source: "agent_1",
		target: "notify_1",
		condition: "not_empty",
	},
];

interface GraphSnapshot {
	nodes: WorkflowNode[];
	edges: WorkflowEdge[];
}

// The editor previews an allowed graph; the Go server repeats all checks
// against the signed event and current workflow revision before any mutation.
export function validateGithubWriteEditor(
	nodes: WorkflowNode[],
	edges: WorkflowEdge[],
	triggerKind: string,
	allowedRepos: string,
): string {
	const writes = nodes.filter(
		(node) =>
			node.kind === "github" &&
			["comment_pr", "create_issue"].includes(
				String(node.config?.action || ""),
			),
	);
	if (!writes.length) return "";
	if (triggerKind !== "github" || !allowedRepos.trim())
		return "Escritas GitHub exigem gatilho GitHub assinado e repositórios permitidos.";
	for (const node of writes) {
		const incoming = edges.filter((edge) => edge.target === node.id);
		if (
			incoming.length !== 1 ||
			!["", "always"].includes(String(incoming[0].condition || ""))
		) {
			return "Cada escrita GitHub precisa de exatamente uma conexão direta de aprovação, sem condição.";
		}
		const parent = nodes.find((item) => item.id === incoming[0].source);
		if (
			parent?.kind !== "approval" ||
			edges.filter((edge) => edge.source === parent.id).length !== 1
		) {
			return "Conecte uma etapa de aprovação dedicada diretamente antes de cada escrita GitHub.";
		}
		if (
			!String(node.config?.plugin_id || "").trim() ||
			!String(node.config?.repo || "").trim()
		) {
			return "Informe o conector Ciatto Ops e o repositório autorizado.";
		}
		const repo = String(node.config?.repo || "")
			.trim()
			.toLowerCase();
		if (
			repo !== "same_as_trigger" &&
			!allowedRepos
				.split(",")
				.some((entry) => entry.trim().toLowerCase() === repo)
		) {
			return "O repositório da escrita precisa constar na lista de repositórios permitidos do gatilho.";
		}
		if (
			node.config?.action === "create_issue" &&
			(!String(node.config?.title || "").trim() ||
				String(node.config?.title || "").length > 200 ||
				String(node.config?.body || "").length > 16000)
		) {
			return "A criação de issue exige título válido (até 200 caracteres) e texto de até 16 mil caracteres.";
		}
		if (
			node.config?.action === "comment_pr" &&
			(!String(node.config?.message || "").trim() ||
				String(node.config?.message || "").length > 8000)
		) {
			return "O comentário em PR exige texto de 1 a 8 mil caracteres.";
		}
	}
	return "";
}

export function WorkflowsPanel({
	bots,
	initialWorkflows,
	initialRuns,
	initialReceipts,
}: {
	bots: Bot[];
	initialWorkflows?: WorkflowItem[];
	initialRuns?: WorkflowRun[];
	initialReceipts?: GithubWriteReceipt[];
}) {
	const triggerId = useId();
	const [workflows, setWorkflows] = useState<WorkflowItem[]>(
		initialWorkflows ?? [],
	);
	const [folders, setFolders] = useState<WorkflowFolder[]>([]);
	const [selectedFolder, setSelectedFolder] = useState("");
	const [newFolderName, setNewFolderName] = useState("");
	const [selectedId, setSelectedId] = useState(initialWorkflows?.[0]?.id || "");
	const [name, setName] = useState(
		initialWorkflows?.[0]?.name || "Pipeline Inteligente",
	);
	const [botId, setBotId] = useState(
		initialWorkflows?.[0]?.bot_id || bots[0]?.id || "ciatto",
	);
	const [folderId, setFolderId] = useState(
		initialWorkflows?.[0]?.folder_id || "",
	);
	const [triggerKind, setTriggerKind] = useState<string>(
		initialWorkflows?.[0]?.trigger_kind || "manual",
	);
	const [quietUnchanged, setQuietUnchanged] = useState(
		Boolean(initialWorkflows?.[0]?.quiet_rules?.suppress_if_unchanged_hash),
	);
	const [githubEvents, setGithubEvents] = useState("issues,pull_request");
	const [githubRepositories, setGithubRepositories] = useState("");
	const [githubWebhookSecret, setGithubWebhookSecret] = useState("");
	const [nodes, setNodes] = useState<WorkflowNode[]>(
		initialWorkflows?.[0]?.nodes || DEFAULT_NODES,
	);
	const [edges, setEdges] = useState<WorkflowEdge[]>(
		initialWorkflows?.[0]?.edges || DEFAULT_EDGES,
	);

	// Real Undo/Redo graph history stack
	const undoStack = useRef<GraphSnapshot[]>([]);
	const redoStack = useRef<GraphSnapshot[]>([]);
	const [historyTick, setHistoryTick] = useState(0);

	const commitGraphChange = (
		nextNodes: WorkflowNode[],
		nextEdges: WorkflowEdge[],
	) => {
		undoStack.current.push({ nodes, edges });
		if (undoStack.current.length > 40) undoStack.current.shift();
		redoStack.current = [];
		setNodes(nextNodes);
		setEdges(nextEdges);
		setHistoryTick((t) => t + 1);
	};

	const handleUndo = () => {
		const prev = undoStack.current.pop();
		if (!prev) return;
		redoStack.current.push({ nodes, edges });
		setNodes(prev.nodes);
		setEdges(prev.edges);
		setHistoryTick((t) => t + 1);
	};

	const handleRedo = () => {
		const next = redoStack.current.pop();
		if (!next) return;
		undoStack.current.push({ nodes, edges });
		setNodes(next.nodes);
		setEdges(next.edges);
		setHistoryTick((t) => t + 1);
	};

	useEffect(() => {
		const onKey = (e: KeyboardEvent) => {
			if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "z") {
				if (e.shiftKey) handleRedo();
				else handleUndo();
			}
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	});

	const [selectedNodeId, setSelectedNodeId] = useState<string>(
		initialWorkflows?.[0]?.nodes?.[0]?.id || DEFAULT_NODES[1].id,
	);
	const [connectFrom, setConnectFrom] = useState<string>("");
	const [draggingId, setDraggingId] = useState<string | null>(null);
	const [runs, setRuns] = useState<WorkflowRun[]>(initialRuns ?? []);
	const [receipts, setReceipts] = useState<GithubWriteReceipt[]>(
		initialReceipts ?? [],
	);
	const [versions, setVersions] = useState<WorkflowVersion[]>([]);
	const [showVersions, setShowVersions] = useState(false);
	const [webhookSecret, setWebhookSecret] = useState("");
	const [busy, setBusy] = useState(false);
	const [message, setMessage] = useState("");
	const [error, setError] = useState("");

	const load = async () => {
		try {
			const [res, fRes] = await Promise.all([
				listWorkflows(),
				listWorkflowFolders().catch(() => ({ folders: [] })),
			]);
			setWorkflows(res.workflows || []);
			setFolders(fRes.folders || []);
			if (!selectedId && res.workflows?.length) {
				selectWorkflow(res.workflows[0]);
			}
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao listar workflows.");
		}
	};

	useEffect(() => {
		if (!initialWorkflows) void load();
	}, []);

	const selectWorkflow = (wf: WorkflowItem) => {
		setSelectedId(wf.id);
		setName(wf.name);
		setBotId(wf.bot_id || bots[0]?.id || "ciatto");
		setFolderId(wf.folder_id || "");
		setTriggerKind(wf.trigger_kind || "manual");
		setGithubEvents(
			wf.github_config?.events?.join(",") || "issues,pull_request",
		);
		setGithubRepositories(wf.github_config?.repositories?.join(",") || "");
		setGithubWebhookSecret("");
		setQuietUnchanged(Boolean(wf.quiet_rules?.suppress_if_unchanged_hash));
		setNodes(wf.nodes?.length ? wf.nodes : DEFAULT_NODES);
		setEdges(wf.edges || []);
		undoStack.current = [];
		redoStack.current = [];
		setSelectedNodeId(wf.nodes?.[0]?.id || "");
		setWebhookSecret("");
		setReceipts([]);
		void listWorkflowRuns(wf.id)
			.then((r) => {
				setRuns(r.runs || []);
				setReceipts(r.github_write_receipts || []);
			})
			.catch(() => {});
		void listWorkflowVersions(wf.id)
			.then((v) => setVersions(v.versions || []))
			.catch(() => {});
	};

	const selectedNode = useMemo(
		() => nodes.find((n) => n.id === selectedNodeId),
		[nodes, selectedNodeId],
	);

	const addNode = (kind: WorkflowNode["kind"]) => {
		const id = `${kind}_${Date.now().toString(36).slice(-4)}`;
		const defaultCfg: Record<string, unknown> =
			kind === "agent" || kind === "model"
				? { prompt: "{{input}}" }
				: kind === "http"
					? { method: "GET", url: "https://" }
					: kind === "loop"
						? {
								mode: "for_each",
								items: "item1,item2",
								max_iterations: 5,
								prompt: "Process {{loop.item}}",
							}
						: kind === "github"
							? {
									action: "get_pull_request",
									repo: "same_as_trigger",
									pull_number: "",
									plugin_id: "",
								}
							: {};
		const next: WorkflowNode = {
			id,
			kind,
			label: kind.toUpperCase(),
			x: 80 + ((nodes.length * 90) % 520),
			y: 60 + ((nodes.length * 45) % 180),
			config: defaultCfg,
		};
		commitGraphChange([...nodes, next], edges);
		setSelectedNodeId(id);
	};

	const handleSave = async () => {
		const githubWriteError = validateGithubWriteEditor(
			nodes,
			edges,
			triggerKind,
			githubRepositories,
		);
		if (githubWriteError) {
			setError(githubWriteError);
			return;
		}
		setBusy(true);
		setError("");
		setMessage("");
		try {
			const res = await saveWorkflow({
				id: selectedId,
				name: name.trim() || "Workflow sem nome",
				bot_id: botId,
				folder_id: folderId,
				trigger_kind: triggerKind,
				quiet_rules: { suppress_if_unchanged_hash: quietUnchanged },
				github_config:
					triggerKind === "github"
						? {
								events: githubEvents
									.split(",")
									.map((s) => s.trim())
									.filter(Boolean),
								repositories: githubRepositories
									.split(",")
									.map((s) => s.trim())
									.filter(Boolean),
							}
						: undefined,
				nodes,
				edges,
			});
			if (res.workflow) {
				selectWorkflow(res.workflow);
			}
			await load();
			// Reveal once AFTER selection and refresh, which reset ephemeral
			// secrets when a workflow is switched. Do not persist in local storage.
			if (res.webhook_secret) setWebhookSecret(res.webhook_secret);
			if (res.github_webhook_secret)
				setGithubWebhookSecret(res.github_webhook_secret);
			setMessage("Workflow v3 salvo com nova versão imutável.");
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha ao salvar workflow.");
		} finally {
			setBusy(false);
		}
	};

	const handleRun = async () => {
		if (!selectedId) {
			setError("Salve o workflow antes de executar.");
			return;
		}
		setBusy(true);
		setError("");
		setMessage("");
		try {
			const run = await runWorkflow(selectedId, {
				source: "ui_manual",
				timestamp: new Date().toISOString(),
			});
			setRuns((prev) => [run, ...prev]);
			setMessage(
				`Execução ${run.status}: ${run.output_text?.slice(0, 120) || "ok"}`,
			);
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha na execução.");
		} finally {
			setBusy(false);
		}
	};

	const handleRunAction = async (action: () => Promise<WorkflowRun>) => {
		setBusy(true);
		setError("");
		try {
			const res = await action();
			setRuns((prev) => [res, ...prev.filter((item) => item.id !== res.id)]);
		} catch (e) {
			setError(
				e instanceof Error
					? e.message
					: "Não foi possível concluir a operação.",
			);
		} finally {
			try {
				const latest = await listWorkflowRuns(selectedId);
				setRuns(latest.runs || []);
				setReceipts(latest.github_write_receipts || []);
			} catch {
				/* keep the last known evidence */
			}
			setBusy(false);
		}
	};

	const visibleWorkflows = selectedFolder
		? workflows.filter((w) => w.folder_id === selectedFolder)
		: workflows;

	return (
		<div className="v2-page" data-history={historyTick}>
			<div className="v2-page-inner">
				<div
					style={{
						display: "flex",
						flexWrap: "wrap",
						justifyContent: "space-between",
						alignItems: "center",
						gap: 10,
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>Fluxos de trabalho</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							Editor com Undo/Redo, saídas estruturadas, versionamento, retomada
							por etapa e triggers GitHub.
						</p>
					</div>
					<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
						<button
							type="button"
							className="v2-icon-btn"
							disabled={undoStack.current.length === 0}
							onClick={handleUndo}
						>
							<WorkspaceIcon name="undo" size={16} /> Desfazer
						</button>
						<button
							type="button"
							className="v2-icon-btn"
							disabled={redoStack.current.length === 0}
							onClick={handleRedo}
						>
							<WorkspaceIcon name="redo" size={16} /> Refazer
						</button>
						<button
							type="button"
							className="v2-icon-btn"
							onClick={() => setShowVersions((v) => !v)}
							disabled={!selectedId}
						>
							<WorkspaceIcon name="clock" size={16} /> Versões (
							{versions.length})
						</button>
						<a
							href="/api/calendar.ics"
							target="_blank"
							rel="noopener noreferrer"
							className="v2-icon-btn"
							style={{ textDecoration: "none" }}
						>
							<WorkspaceIcon name="calendar" size={16} /> Calendário
						</a>
						<button
							type="button"
							className="v2-icon-btn"
							onClick={() => {
								setSelectedId("");
								setName("Novo Workflow");
								setTriggerKind("manual");
								setNodes(DEFAULT_NODES);
								setEdges(DEFAULT_EDGES);
								setRuns([]);
								setReceipts([]);
								setVersions([]);
								setWebhookSecret("");
							}}
						>
							+ Novo
						</button>
						<button
							type="button"
							className="v2-icon-btn"
							onClick={() => void handleSave()}
							disabled={busy}
						>
							<WorkspaceIcon name="save" size={16} /> Salvar
						</button>
						<button
							type="button"
							className="v2-icon-btn primary"
							onClick={() => void handleRun()}
							disabled={busy || !selectedId}
						>
							<WorkspaceIcon name="play" size={16} /> Executar
						</button>
					</div>
				</div>

				{error && <div className="v2-toast err">{error}</div>}
				{message && <div className="v2-toast">{message}</div>}

				<div className="v2-workflow-layout">
					<div className="v2-card" style={{ padding: 12, gap: 10 }}>
						<strong style={{ fontSize: 12.5 }}>
							Pastas & Fluxos ({visibleWorkflows.length})
						</strong>
						<select
							className="v2-select"
							value={selectedFolder}
							onChange={(e) => setSelectedFolder(e.target.value)}
						>
							<option value="">Todas as pastas</option>
							{folders.map((f) => (
								<option key={f.id} value={f.id}>
									📁 {f.name}
								</option>
							))}
						</select>
						<div style={{ display: "flex", gap: 4 }}>
							<input
								className="v2-input"
								placeholder="Nova pasta"
								value={newFolderName}
								onChange={(e) => setNewFolderName(e.target.value)}
							/>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={async () => {
									if (!newFolderName.trim()) return;
									const f = await saveWorkflowFolder(newFolderName.trim());
									setFolders((prev) => [...prev, f]);
									setNewFolderName("");
								}}
							>
								+
							</button>
						</div>
						<div className="v2-file-list">
							{visibleWorkflows.map((wf) => (
								<div key={wf.id} style={{ display: "flex", gap: 4 }}>
									<button
										type="button"
										className="v2-file-row"
										style={{
											borderColor:
												wf.id === selectedId ? "var(--v2-accent)" : undefined,
										}}
										onClick={() => selectWorkflow(wf)}
									>
										<span>{wf.name}</span>
										<small>
											{wf.trigger_kind} · v{wf.current_version || 1}
										</small>
									</button>
									<button
										type="button"
										className="v2-mini-btn"
										onClick={async () => {
											await deleteWorkflow(wf.id);
											setWorkflows((prev) =>
												prev.filter((x) => x.id !== wf.id),
											);
											if (selectedId === wf.id) setSelectedId("");
										}}
									>
										×
									</button>
								</div>
							))}
						</div>
					</div>

					<div
						style={{
							display: "flex",
							flexDirection: "column",
							gap: 12,
							minWidth: 0,
						}}
					>
						<div
							className="v2-card"
							style={{
								flexDirection: "row",
								flexWrap: "wrap",
								gap: 10,
								padding: 12,
								alignItems: "center",
							}}
						>
							<input
								className="v2-input"
								style={{ flex: "1 1 180px" }}
								value={name}
								onChange={(e) => setName(e.target.value)}
								placeholder="Nome do workflow"
							/>
							<select
								className="v2-select"
								value={triggerKind}
								onChange={(e) => setTriggerKind(e.target.value)}
							>
								<option value="manual">Manual</option>
								<option value="cron">Cron / Agenda (.ics)</option>
								<option value="webhook">Webhook HTTPS</option>
								<option value="github">GitHub Issues / PRs</option>
							</select>
							<select
								className="v2-select"
								value={folderId}
								onChange={(e) => setFolderId(e.target.value)}
							>
								<option value="">Sem pasta</option>
								{folders.map((f) => (
									<option key={f.id} value={f.id}>
										{f.name}
									</option>
								))}
							</select>
							<select
								className="v2-select"
								value={botId}
								onChange={(e) => setBotId(e.target.value)}
							>
								{bots.map((b) => (
									<option key={b.id} value={b.id}>
										{b.name}
									</option>
								))}
							</select>
							<label
								style={{
									display: "inline-flex",
									alignItems: "center",
									gap: 4,
									fontSize: 12,
								}}
							>
								<input
									type="checkbox"
									checked={quietUnchanged}
									onChange={(e) => setQuietUnchanged(e.target.checked)}
								/>
								Rotina silenciosa (sem novidades)
							</label>
						</div>

						{triggerKind === "github" && (
							<div className="v2-card" style={{ padding: 10 }}>
								<label htmlFor={triggerId + "-events"} style={{ fontSize: 12 }}>
									Eventos GitHub (ex.: issues, pull_request, issue_comment):
								</label>
								<input
									id={triggerId + "-events"}
									className="v2-input"
									value={githubEvents}
									onChange={(e) => setGithubEvents(e.target.value)}
								/>
								<label htmlFor={triggerId + "-repos"} style={{ fontSize: 12 }}>
									Repositórios permitidos (owner/repo, separados por vírgulas;
									até 20):
								</label>
								<input
									id={triggerId + "-repos"}
									className="v2-input"
									value={githubRepositories}
									onChange={(e) => setGithubRepositories(e.target.value)}
									placeholder="ciatto/ciatto-bot, ciatto/ciatto-ai"
								/>
								<span style={{ fontSize: 11, color: "var(--v2-muted)" }}>
									Apenas eventos com assinatura GitHub SHA-256 válida são
									processados. Use o mesmo segredo em todos os repositórios.
								</span>
								<span style={{ fontSize: 11, color: "var(--v2-muted)" }}>
									Gatilhos GitHub executam workflows assinados. Saídas de
									mutação GitHub exigem conector autenticado e recibo externo;
									sem ele, a etapa falha explicitamente (não publica comentários
									fictícios).
								</span>
							</div>
						)}

						{showVersions && (
							<div className="v2-card" style={{ padding: 10, gap: 6 }}>
								<strong style={{ fontSize: 12.5 }}>
									Histórico de Versões ({versions.length})
								</strong>
								{versions.map((v) => (
									<div
										key={v.version}
										style={{
											display: "flex",
											justifyContent: "space-between",
											alignItems: "center",
											fontSize: 12,
										}}
									>
										<span>
											<strong>v{v.version}</strong> · {v.name}{" "}
											{v.change_note ? `(${v.change_note})` : ""}
										</span>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={async () => {
												await restoreWorkflowVersion(selectedId, v.version);
												await load();
												setMessage(`Versão v${v.version} restaurada!`);
											}}
										>
											Restaurar v{v.version}
										</button>
									</div>
								))}
							</div>
						)}

						{githubWebhookSecret && triggerKind === "github" && (
							<div
								className="v2-card"
								role="status"
								style={{ padding: 10, borderColor: "var(--v2-accent)" }}
							>
								<strong>Segredo GitHub — exibido somente após a criação</strong>
								<p style={{ fontSize: 12, margin: 0 }}>
									Cadastre este valor no GitHub em Webhook secret (Content type
									application/json). Não é a chave X-Ciatto-Webhook-Secret.
								</p>
								<code style={{ fontSize: 12, overflowWrap: "anywhere" }}>
									{githubWebhookSecret}
								</code>
							</div>
						)}

						{webhookSecret && triggerKind === "webhook" && (
							<div
								className="v2-card"
								style={{ padding: 10, borderColor: "var(--v2-accent)" }}
							>
								<strong style={{ fontSize: 12 }}>
									Webhook pronto (header X-Ciatto-Webhook-Secret):
								</strong>
								<code style={{ fontSize: 12 }}>{webhookSecret}</code>
							</div>
						)}

						<div className="v2-card" style={{ padding: 12 }}>
							<div
								style={{
									display: "flex",
									flexWrap: "wrap",
									gap: 6,
									alignItems: "center",
								}}
							>
								<strong style={{ fontSize: 12, marginRight: 6 }}>
									Adicionar nó:
								</strong>
								{(
									[
										"trigger",
										"agent",
										"model",
										"approval",
										"loop",
										"condition",
										"http",
										"browser",
										"github",
										"delay",
										"notify",
									] as const
								).map((k) => (
									<button
										key={k}
										type="button"
										className="v2-mini-btn"
										onClick={() => addNode(k)}
									>
										+ {k}
									</button>
								))}
								{connectFrom && (
									<span className="v2-badge warn">
										Clique no destino para conectar a partir de {connectFrom}
									</span>
								)}
							</div>

							<div
								style={{
									position: "relative",
									height: 310,
									border: "1px solid var(--v2-border)",
									borderRadius: 12,
									background: "var(--v2-bg)",
									overflow: "hidden",
								}}
								onMouseMove={(e) => {
									if (!draggingId) return;
									const rect = e.currentTarget.getBoundingClientRect();
									const x = Math.max(
										10,
										Math.min(rect.width - 170, e.clientX - rect.left - 75),
									);
									const y = Math.max(
										10,
										Math.min(rect.height - 65, e.clientY - rect.top - 22),
									);
									setNodes((prev) =>
										prev.map((n) => (n.id === draggingId ? { ...n, x, y } : n)),
									);
								}}
								onMouseUp={() => setDraggingId(null)}
							>
								<svg
									width="100%"
									height="100%"
									style={{
										position: "absolute",
										inset: 0,
										pointerEvents: "none",
									}}
								>
									<title>Conexões entre etapas do workflow</title>
									{edges.map((edge) => {
										const src = nodes.find((n) => n.id === edge.source);
										const dst = nodes.find((n) => n.id === edge.target);
										if (!src || !dst) return null;
										const x1 = src.x + 150;
										const y1 = src.y + 24;
										const x2 = dst.x;
										const y2 = dst.y + 24;
										const cx = (x1 + x2) / 2;
										return (
											<path
												key={edge.id}
												d={`M ${x1} ${y1} C ${cx} ${y1}, ${cx} ${y2}, ${x2} ${y2}`}
												fill="none"
												stroke={
													edge.condition === "loop_back"
														? "#f59e0b"
														: "var(--v2-accent)"
												}
												strokeDasharray={
													edge.condition === "loop_back" ? "4 4" : undefined
												}
												strokeWidth="2"
												strokeOpacity="0.75"
											/>
										);
									})}
								</svg>

								{nodes.map((node) => (
									<div
										key={node.id}
										role="button"
										tabIndex={0}
										style={{
											position: "absolute",
											left: node.x,
											top: node.y,
											width: 150,
											padding: "8px 10px",
											borderRadius: 10,
											border: `1px solid ${node.id === selectedNodeId ? "var(--v2-accent)" : "var(--v2-border-strong)"}`,
											background: "var(--v2-surface)",
											cursor: "grab",
											fontSize: 12,
											boxShadow: "0 4px 12px rgba(0,0,0,0.2)",
										}}
										onMouseDown={() => setDraggingId(node.id)}
										onClick={() => {
											if (connectFrom && connectFrom !== node.id) {
												const cond =
													node.kind === "loop" &&
													nodes.findIndex((x) => x.id === connectFrom) >
														nodes.findIndex((x) => x.id === node.id)
														? "loop_back"
														: "always";
												commitGraphChange(nodes, [
													...edges,
													{
														id: `e_${Date.now().toString(36)}`,
														source: connectFrom,
														target: node.id,
														condition: cond,
													},
												]);
												setConnectFrom("");
											} else {
												setSelectedNodeId(node.id);
											}
										}}
									>
										<div
											style={{
												fontSize: 10,
												textTransform: "uppercase",
												color: "var(--v2-accent)",
												fontWeight: 700,
											}}
										>
											{node.kind}
										</div>
										<div
											style={{
												fontWeight: 600,
												whiteSpace: "nowrap",
												overflow: "hidden",
												textOverflow: "ellipsis",
											}}
										>
											{node.label}
										</div>
									</div>
								))}
							</div>
						</div>

						{selectedNode && (
							<div className="v2-card v2-form-grid" style={{ padding: 12 }}>
								<div
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "center",
									}}
								>
									<strong>
										Nó: {selectedNode.id} ({selectedNode.kind})
									</strong>
									<div style={{ display: "flex", gap: 6 }}>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={() => setConnectFrom(selectedNode.id)}
										>
											🔗 Conectar a…
										</button>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={() => {
												commitGraphChange(
													nodes.filter((n) => n.id !== selectedNode.id),
													edges.filter(
														(e) =>
															e.source !== selectedNode.id &&
															e.target !== selectedNode.id,
													),
												);
												setSelectedNodeId("");
											}}
										>
											Remover nó
										</button>
									</div>
								</div>
								<label>
									Rótulo
									<input
										className="v2-input"
										value={selectedNode.label}
										onChange={(e) =>
											setNodes((prev) =>
												prev.map((n) =>
													n.id === selectedNode.id
														? { ...n, label: e.target.value }
														: n,
												),
											)
										}
									/>
								</label>
								{(selectedNode.kind === "agent" ||
									selectedNode.kind === "model" ||
									selectedNode.kind === "loop") && (
									<label>
										Prompt (suporta {"{{input}}"}, {"{{loop.item}}"},{" "}
										{"{{nodes.<id>.campo}}"})
										<textarea
											className="v2-textarea"
											rows={2}
											value={String(selectedNode.config?.prompt || "")}
											onChange={(e) =>
												setNodes((prev) =>
													prev.map((n) =>
														n.id === selectedNode.id
															? {
																	...n,
																	config: {
																		...(n.config || {}),
																		prompt: e.target.value,
																	},
																}
															: n,
													),
												)
											}
										/>
									</label>
								)}
								{selectedNode.kind === "loop" && (
									<div style={{ display: "flex", gap: 8 }}>
										<input
											className="v2-input"
											placeholder="Itens separados por vírgula"
											value={String(selectedNode.config?.items || "")}
											onChange={(e) =>
												setNodes((prev) =>
													prev.map((n) =>
														n.id === selectedNode.id
															? {
																	...n,
																	config: {
																		...(n.config || {}),
																		items: e.target.value,
																	},
																}
															: n,
													),
												)
											}
										/>
										<input
											className="v2-input"
											style={{ maxWidth: 90 }}
											type="number"
											value={Number(selectedNode.config?.max_iterations || 5)}
											onChange={(e) =>
												setNodes((prev) =>
													prev.map((n) =>
														n.id === selectedNode.id
															? {
																	...n,
																	config: {
																		...(n.config || {}),
																		max_iterations: Number(e.target.value) || 5,
																	},
																}
															: n,
													),
												)
											}
										/>
									</div>
								)}
								{(selectedNode.kind === "http" ||
									selectedNode.kind === "browser") && (
									<label>
										URL
										<input
											className="v2-input"
											value={String(selectedNode.config?.url || "")}
											onChange={(e) =>
												setNodes((prev) =>
													prev.map((n) =>
														n.id === selectedNode.id
															? {
																	...n,
																	config: {
																		...(n.config || {}),
																		url: e.target.value,
																	},
																}
															: n,
													),
												)
											}
										/>
									</label>
								)}
								{selectedNode.kind === "notify" && (
									<label>
										Mensagem
										<input
											className="v2-input"
											value={String(selectedNode.config?.message || "")}
											onChange={(e) =>
												setNodes((prev) =>
													prev.map((n) =>
														n.id === selectedNode.id
															? {
																	...n,
																	config: {
																		...(n.config || {}),
																		message: e.target.value,
																	},
																}
															: n,
													),
												)
											}
										/>
									</label>
								)}
								{selectedNode.kind === "github" && (
									<div
										style={{ display: "flex", flexDirection: "column", gap: 9 }}
									>
										<span style={{ fontSize: 12, color: "var(--v2-muted)" }}>
											Consultas e alterações GitHub usam somente o conector
											Ciatto Ops autorizado ao agente. Para criar issues ou
											comentar em PRs, conecte uma etapa de aprovação exclusiva
											diretamente antes da ação. O proprietário revisa
											repositório, conteúdo e hash antes do envio, com recibo
											externo durável.
										</span>
										<label>
											Ação GitHub
											<select
												className="v2-select"
												value={String(
													selectedNode.config?.action || "get_pull_request",
												)}
												onChange={(e) =>
													setNodes((prev) =>
														prev.map((n) =>
															n.id === selectedNode.id
																? {
																		...n,
																		config: {
																			...(n.config || {}),
																			action: e.target.value,
																		},
																	}
																: n,
														),
													)
												}
											>
												<option value="get_pull_request">
													Consultar pull request
												</option>
												<option value="get_issue">Consultar issue</option>
												<option value="comment_pr">
													Comentar em pull request (aprovação obrigatória)
												</option>
												<option value="create_issue">
													Criar issue (aprovação obrigatória)
												</option>
												{![
													"get_pull_request",
													"get_issue",
													"comment_pr",
													"create_issue",
												].includes(
													String(selectedNode.config?.action || ""),
												) && (
													<option
														value={String(selectedNode.config?.action || "")}
													>
														Legado não conectado — bloqueado
													</option>
												)}
											</select>
										</label>
										<label>
											ID do conector Ciatto Ops autorizado
											<input
												className="v2-input"
												required
												value={String(selectedNode.config?.plugin_id || "")}
												placeholder="plugin_…"
												onChange={(e) =>
													setNodes((prev) =>
														prev.map((n) =>
															n.id === selectedNode.id
																? {
																		...n,
																		config: {
																			...(n.config || {}),
																			plugin_id: e.target.value,
																		},
																	}
																: n,
														),
													)
												}
											/>
										</label>
										<label>
											Repositório autorizado
											<input
												className="v2-input"
												value={String(selectedNode.config?.repo || "")}
												placeholder="same_as_trigger ou owner/repo"
												onChange={(e) =>
													setNodes((prev) =>
														prev.map((n) =>
															n.id === selectedNode.id
																? {
																		...n,
																		config: {
																			...(n.config || {}),
																			repo: e.target.value,
																		},
																	}
																: n,
														),
													)
												}
											/>
										</label>
										{selectedNode.config?.action !== "create_issue" && (
											<label>
												Número (opcional quando o PR/issue vem do evento GitHub
												assinado)
												<input
													className="v2-input"
													type="number"
													min={1}
													value={String(
														selectedNode.config?.action === "get_issue"
															? selectedNode.config?.issue_number || ""
															: selectedNode.config?.pull_number || "",
													)}
													onChange={(e) => {
														const field =
															selectedNode.config?.action === "get_issue"
																? "issue_number"
																: "pull_number";
														setNodes((prev) =>
															prev.map((n) =>
																n.id === selectedNode.id
																	? {
																			...n,
																			config: {
																				...(n.config || {}),
																				[field]: e.target.value,
																			},
																		}
																	: n,
															),
														);
													}}
												/>
											</label>
										)}
										{selectedNode.config?.action === "create_issue" && (
											<>
												<label>
													Título da issue
													<input
														className="v2-input"
														maxLength={200}
														required
														value={String(selectedNode.config?.title || "")}
														onChange={(e) =>
															setNodes((prev) =>
																prev.map((n) =>
																	n.id === selectedNode.id
																		? {
																				...n,
																				config: {
																					...(n.config || {}),
																					title: e.target.value,
																				},
																			}
																		: n,
																),
															)
														}
													/>
												</label>
												<label>
													Descrição da issue
													<textarea
														className="v2-input"
														rows={5}
														maxLength={16000}
														value={String(selectedNode.config?.body || "")}
														onChange={(e) =>
															setNodes((prev) =>
																prev.map((n) =>
																	n.id === selectedNode.id
																		? {
																				...n,
																				config: {
																					...(n.config || {}),
																					body: e.target.value,
																				},
																			}
																		: n,
																),
															)
														}
													/>
												</label>
											</>
										)}
										{selectedNode.config?.action === "comment_pr" && (
											<label>
												Texto do comentário no pull request
												<textarea
													className="v2-input"
													rows={5}
													maxLength={8000}
													required
													value={String(selectedNode.config?.message || "")}
													onChange={(e) =>
														setNodes((prev) =>
															prev.map((n) =>
																n.id === selectedNode.id
																	? {
																			...n,
																			config: {
																				...(n.config || {}),
																				message: e.target.value,
																			},
																		}
																	: n,
															),
														)
													}
												/>
											</label>
										)}
									</div>
								)}
							</div>
						)}

						{receipts.length > 0 && (
							<div
								className="v2-card"
								style={{ padding: 12, display: "grid", gap: 8 }}
							>
								<strong>Recibos de operações GitHub</strong>
								{receipts.map((receipt) => (
									<div
										key={receipt.approval_run_id + ":" + receipt.node_id}
										style={{
											borderTop: "1px solid var(--v2-border)",
											paddingTop: 8,
											display: "grid",
											gap: 4,
											fontSize: 12,
										}}
									>
										<strong>
											{receipt.action === "create_issue"
												? "Criar issue"
												: "Comentar no PR"}{" "}
											· {receipt.repository}
											{receipt.target_number
												? " #" + receipt.target_number
												: ""}
										</strong>
										<span>
											{receipt.status === "succeeded"
												? "Efeito externo verificado"
												: receipt.status === "unknown"
													? "Resultado desconhecido — não reenviar"
													: receipt.status === "executing"
														? "Execução reservada — aguardar verificação"
														: "Aprovado — ainda sem recibo externo"}
										</span>
										{receipt.status === "succeeded" &&
											receipt.external_url?.startsWith(
												"https://github.com/",
											) && (
												<a
													href={receipt.external_url}
													target="_blank"
													rel="noopener noreferrer"
												>
													Abrir recibo no GitHub
												</a>
											)}
										<span
											style={{
												overflowWrap: "anywhere",
												color: "var(--v2-muted)",
											}}
										>
											Revisão {receipt.workflow_version} ·{" "}
											{receipt.approval_run_id} · SHA-256 {receipt.request_hash}
										</span>
										{(receipt.status === "unknown" ||
											receipt.status === "executing") && (
											<GithubReceiptReconcileForm
												receipt={receipt}
												workflowId={selectedId}
												onVerified={(verified) =>
													setReceipts((prev) =>
														prev.map((item) =>
															item.approval_run_id ===
																verified.approval_run_id &&
															item.node_id === verified.node_id
																? verified
																: item,
														),
													)
												}
											/>
										)}
									</div>
								))}
							</div>
						)}
						<div className="v2-card" style={{ padding: 12 }}>
							<strong style={{ fontSize: 13 }}>
								Execuções & Acompanhamento por Etapa ({runs.length})
							</strong>
							{runs.length === 0 ? (
								<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
									Nenhuma execução registrada para este workflow.
								</div>
							) : (
								runs.map((r) => (
									<div
										key={r.id}
										style={{
											borderTop: "1px solid var(--v2-border)",
											paddingTop: 8,
											fontSize: 12,
											display: "flex",
											flexDirection: "column",
											gap: 6,
										}}
									>
										{r.status === "awaiting_approval" &&
											r.github_write_review && (
												<div
													style={{
														border: "1px solid var(--v2-border)",
														borderRadius: 8,
														padding: 10,
														display: "grid",
														gap: 6,
													}}
													aria-label="Revisão de alteração no GitHub"
												>
													<strong>Operação GitHub com alteração externa</strong>
													<span>
														{r.github_write_review.action === "comment_pr"
															? "Comentar no PR"
															: "Criar issue"}{" "}
														· {r.github_write_review.repository}
														{r.github_write_review.target_number
															? ` #${r.github_write_review.target_number}`
															: ""}
													</span>
													{r.github_write_review.title && (
														<strong>{r.github_write_review.title}</strong>
													)}
													<div
														style={{
															whiteSpace: "pre-wrap",
															overflowWrap: "anywhere",
															maxHeight: 160,
															overflowY: "auto",
														}}
													>
														{r.github_write_review.body}
													</div>
													<span
														style={{
															color: "var(--v2-muted)",
															overflowWrap: "anywhere",
														}}
													>
														Revisão {r.github_write_review.workflow_version} ·
														SHA-256 {r.github_write_review.request_hash}
													</span>
													{r.github_write_review.receipt_marker && (
														<span
															style={{
																overflowWrap: "anywhere",
																color: "var(--v2-muted)",
															}}
														>
															Referência de correlação anexada ao texto no
															GitHub: {r.github_write_review.receipt_marker}
														</span>
													)}
													<span style={{ color: "var(--v2-muted)" }}>
														A aprovação autoriza somente este conteúdo e
														destino; não concede permissões adicionais ao
														agente.
													</span>
												</div>
											)}
										<div
											style={{
												display: "flex",
												justifyContent: "space-between",
												alignItems: "center",
												gap: 6,
											}}
										>
											<span
												className={`v2-badge ${r.status === "succeeded" ? "ok" : r.status === "awaiting_approval" ? "warn" : "err"}`}
											>
												{r.status} {r.suppressed_by_quiet ? "(quiet)" : ""}
											</span>
											<div
												style={{
													display: "flex",
													gap: 6,
													alignItems: "center",
												}}
											>
												{r.status === "awaiting_approval" && (
													<>
														<button
															type="button"
															className="v2-mini-btn v2-btn-primary"
															disabled={busy}
															onClick={async () => {
																await handleRunAction(() =>
																	approveWorkflowRun(
																		selectedId,
																		r.id,
																		true,
																		r.github_write_review?.request_hash || "",
																	),
																);
															}}
														>
															✓ Aprovar Etapa
														</button>
														<button
															type="button"
															className="v2-mini-btn"
															disabled={busy}
															onClick={async () => {
																await handleRunAction(() =>
																	approveWorkflowRun(selectedId, r.id, false),
																);
															}}
														>
															× Negar
														</button>
													</>
												)}
												{r.status === "failed" && (
													<button
														type="button"
														className="v2-mini-btn"
														disabled={busy}
														onClick={async () => {
															await handleRunAction(() =>
																resumeWorkflowRun(selectedId, r.id),
															);
														}}
													>
														↻ Retomar da Etapa
													</button>
												)}
												<small style={{ color: "var(--v2-muted)" }}>
													{r.trigger_source}
												</small>
											</div>
										</div>
										{r.node_states && r.node_states.length > 0 && (
											<div
												style={{ display: "flex", flexWrap: "wrap", gap: 4 }}
											>
												{r.node_states.map((ns) => (
													<span
														key={ns.node_id}
														className={`v2-badge ${ns.status === "succeeded" ? "ok" : ns.status === "failed" ? "err" : ""}`}
													>
														{ns.label}: {ns.status}
													</span>
												))}
											</div>
										)}
										{r.output_text && <div>{r.output_text}</div>}
										{r.error_message && (
											<div style={{ color: "var(--v2-danger)" }}>
												{r.error_message}
											</div>
										)}
									</div>
								))
							)}
						</div>
					</div>
				</div>
			</div>
		</div>
	);
}
