import { useCallback, useEffect, useState } from "react";
import {
	cancelTrainingJob,
	createTrainingDataset,
	createTrainingJob,
	downloadTrainingDataset,
	fetchRunners,
	fetchWorkspace,
	listTrainingDatasets,
	listTrainingDeployments,
	listTrainingJobs,
	newIdempotencyKey,
	promoteTrainingJob,
	revokeTrainingDataset,
	rollbackTrainingDeployment,
} from "../../api";
import type {
	Bot,
	RunnerNode,
	TrainingDataset,
	TrainingDeployment,
	TrainingExample,
	TrainingJob,
} from "../../types";

import { NanoTrainingPanel } from "./NanoTrainingPanel";

function blankExample(): TrainingExample {
	return {
		id: newIdempotencyKey("example"),
		group_id: "",
		approval_ref: "",
		kind: "support",
		instruction: "",
		context: "",
		completion: "",
		approved: false,
		verified: false,
		holdout: false,
	};
}

export function TrainingDatasetsPanel({
	initialDatasets,
}: {
	initialDatasets?: TrainingDataset[];
}) {
	const [datasets, setDatasets] = useState<TrainingDataset[]>(
		initialDatasets ?? [],
	);
	const [jobs, setJobs] = useState<TrainingJob[]>([]);
	const [runners, setRunners] = useState<RunnerNode[]>([]);
	const [bots, setBots] = useState<Bot[]>([]);
	const [deployments, setDeployments] = useState<TrainingDeployment[]>([]);
	const [selectedBotID, setSelectedBotID] = useState("");
	const [name, setName] = useState("");
	const [version, setVersion] = useState(1);
	const [examples, setExamples] = useState<TrainingExample[]>([blankExample()]);
	const [busy, setBusy] = useState(false);
	const [notice, setNotice] = useState("");
	const [error, setError] = useState("");

	const reload = useCallback(async () => {
		const [
			datasetResult,
			jobResult,
			runnerResult,
			workspace,
			deploymentResult,
		] = await Promise.all([
			listTrainingDatasets(),
			listTrainingJobs(),
			fetchRunners(),
			fetchWorkspace(),
			listTrainingDeployments(),
		]);
		const activeBots = (workspace.bots ?? []).filter(
			(bot) => bot.status === "active" && !bot.archived,
		);
		setDatasets(datasetResult.datasets ?? []);
		setJobs(jobResult.jobs ?? []);
		setRunners(runnerResult.runners ?? []);
		setBots(activeBots);
		setDeployments(deploymentResult.deployments ?? []);
		setSelectedBotID((current) => current || activeBots[0]?.id || "");
	}, []);
	useEffect(() => {
		if (!initialDatasets)
			void reload().catch((e) =>
				setError(
					e instanceof Error
						? e.message
						: "Sem permissão para visualizar datasets.",
				),
			);
	}, [initialDatasets, reload]);

	const updateExample = (id: string, patch: Partial<TrainingExample>) => {
		setExamples((current) =>
			current.map((example) =>
				example.id === id ? { ...example, ...patch } : example,
			),
		);
	};
	const run = async (fn: () => Promise<void>) => {
		setBusy(true);
		setError("");
		setNotice("");
		try {
			await fn();
		} catch (e) {
			setError(e instanceof Error ? e.message : "Operação indisponível.");
		} finally {
			setBusy(false);
		}
	};

	return (
		<div
			className="v2-page"
			style={{ display: "flex", flexDirection: "column", gap: 14 }}
		>
			{!initialDatasets && <NanoTrainingPanel runners={runners} />}
			<div className="v2-card" style={{ gap: 10 }}>
				<strong>Datasets de treinamento — preparação para Ciatto AI</strong>
				<p style={{ fontSize: 13, margin: 0, color: "var(--v2-muted)" }}>
					Exemplos privados e versionados. Somente o proprietário do workspace
					pode criar, exportar ou revogar. Criar um dataset não treina modelos,
					não envia dados a provedores e não importa conversas automaticamente.
					O treinamento exige confirmação separada, roda somente no runner MLX
					privado e produz um adapter que também exige promoção explícita.
				</p>
				{error && (
					<div className="v2-toast err" role="alert">
						{error}
					</div>
				)}
				{notice && (
					<div className="v2-toast" role="status">
						{notice}
					</div>
				)}
				<form
					style={{ display: "flex", flexDirection: "column", gap: 10 }}
					onSubmit={(e) => {
						e.preventDefault();
						void run(async () => {
							const saved = await createTrainingDataset({
								name: name.trim(),
								version,
								examples,
							});
							setNotice(
								saved.review_complete
									? `Dataset ${saved.name} v${saved.version} criado. Revisão concluída e pronto para exportação.`
									: `Dataset ${saved.name} v${saved.version} registrado, aguardando revisão dos exemplos.`,
							);
							setExamples([blankExample()]);
							setVersion(saved.version + 1);
							await reload();
						});
					}}
				>
					<div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
						<label
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 4,
								flex: 2,
								minWidth: 180,
							}}
						>
							Nome (letras minúsculas, números, hífen)
							<input
								className="v2-input"
								required
								minLength={2}
								maxLength={64}
								pattern="[a-z0-9][a-z0-9_-]+"
								placeholder="suporte-produto"
								value={name}
								onChange={(e) => setName(e.target.value)}
							/>
						</label>
						<label
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 4,
								minWidth: 95,
							}}
						>
							Versão
							<input
								className="v2-input"
								type="number"
								min={1}
								max={1000000}
								required
								value={version}
								onChange={(e) => setVersion(Number(e.target.value))}
							/>
						</label>
					</div>

					<strong>Exemplos revisados ({examples.length}/256)</strong>
					{examples.map((example, index) => (
						<div
							key={example.id}
							className="v2-card"
							style={{ gap: 8, border: "1px solid var(--v2-border, #444)" }}
						>
							<div
								style={{
									display: "flex",
									justifyContent: "space-between",
									alignItems: "center",
								}}
							>
								<strong>Exemplo {index + 1}</strong>
								<button
									className="v2-mini-btn"
									type="button"
									disabled={examples.length === 1 || busy}
									onClick={() =>
										setExamples((current) =>
											current.filter((item) => item.id !== example.id),
										)
									}
								>
									Remover
								</button>
							</div>
							<label
								style={{ display: "flex", flexDirection: "column", gap: 4 }}
							>
								Categoria
								<select
									className="v2-select"
									value={example.kind}
									onChange={(e) =>
										updateExample(example.id, { kind: e.target.value })
									}
								>
									<option value="support">Suporte</option>
									<option value="operations">Operações</option>
									<option value="documentation">Documentação</option>
									<option value="code">Código</option>
								</select>
							</label>
							<label
								style={{ display: "flex", flexDirection: "column", gap: 4 }}
							>
								Instrução do usuário
								<textarea
									required
									className="v2-textarea"
									rows={2}
									value={example.instruction}
									onChange={(e) =>
										updateExample(example.id, { instruction: e.target.value })
									}
								/>
							</label>
							<label
								style={{ display: "flex", flexDirection: "column", gap: 4 }}
							>
								Contexto (opcional)
								<textarea
									className="v2-textarea"
									rows={2}
									value={example.context}
									onChange={(e) =>
										updateExample(example.id, { context: e.target.value })
									}
								/>
							</label>
							<label
								style={{ display: "flex", flexDirection: "column", gap: 4 }}
							>
								Resposta esperada
								<textarea
									required
									className="v2-textarea"
									rows={2}
									value={example.completion}
									onChange={(e) =>
										updateExample(example.id, { completion: e.target.value })
									}
								/>
							</label>
							<div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
								<label
									style={{
										display: "flex",
										flexDirection: "column",
										gap: 4,
										flex: 1,
										minWidth: 155,
									}}
								>
									Grupo / origem
									<input
										required
										className="v2-input"
										value={example.group_id}
										onChange={(e) =>
											updateExample(example.id, { group_id: e.target.value })
										}
									/>
								</label>
								<label
									style={{
										display: "flex",
										flexDirection: "column",
										gap: 4,
										flex: 1,
										minWidth: 155,
									}}
								>
									Referência da revisão humana
									<input
										className="v2-input"
										placeholder="review-ticket-123"
										value={example.approval_ref}
										onChange={(e) =>
											updateExample(example.id, {
												approval_ref: e.target.value,
											})
										}
									/>
								</label>
							</div>
							<div style={{ display: "flex", gap: 12, flexWrap: "wrap" }}>
								<label>
									<input
										type="checkbox"
										checked={example.approved}
										onChange={(e) =>
											updateExample(example.id, { approved: e.target.checked })
										}
									/>{" "}
									Aprovação explícita
								</label>
								<label>
									<input
										type="checkbox"
										checked={example.verified}
										onChange={(e) =>
											updateExample(example.id, { verified: e.target.checked })
										}
									/>{" "}
									Resultado verificado
								</label>
								<label>
									<input
										type="checkbox"
										checked={example.holdout}
										onChange={(e) =>
											updateExample(example.id, { holdout: e.target.checked })
										}
									/>{" "}
									Conjunto de avaliação (holdout)
								</label>
							</div>
						</div>
					))}
					<div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
						<button
							type="button"
							className="v2-icon-btn"
							disabled={busy || examples.length >= 256}
							onClick={() =>
								setExamples((current) => [...current, blankExample()])
							}
						>
							+ Adicionar exemplo
						</button>
						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={busy || !name.trim()}
						>
							Salvar versão imutável
						</button>
					</div>
				</form>
			</div>
			<div className="v2-card" style={{ gap: 8 }}>
				<div
					style={{
						display: "flex",
						gap: 8,
						justifyContent: "space-between",
						alignItems: "center",
						flexWrap: "wrap",
					}}
				>
					<strong>Versões privadas ({datasets.length})</strong>
					<button
						type="button"
						className="v2-icon-btn"
						disabled={busy}
						onClick={() => void run(reload)}
					>
						Atualizar
					</button>
				</div>
				{datasets.length === 0 && (
					<p style={{ margin: 0, color: "var(--v2-muted)" }}>
						Nenhum dataset cadastrado neste workspace.
					</p>
				)}
				{datasets.map((dataset) => (
					<div
						key={dataset.id}
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
							gap: 9,
							flexWrap: "wrap",
						}}
					>
						<div style={{ display: "flex", flexDirection: "column", gap: 4 }}>
							<strong>
								{dataset.name} · v{dataset.version}
							</strong>
							<span style={{ fontSize: 12, overflowWrap: "anywhere" }}>
								SHA-256: <code>{dataset.sha256}</code>
							</span>
							<span style={{ fontSize: 12, color: "var(--v2-muted)" }}>
								{dataset.example_count} exemplos ·{" "}
								{dataset.byte_size.toLocaleString("pt-BR")} bytes ·{" "}
								{dataset.revoked_at
									? "Revogado"
									: dataset.review_complete
										? "Revisado"
										: "Não revisado — registre nova versão"}
							</span>
						</div>
						<div style={{ display: "flex", gap: 7 }}>
							<button
								type="button"
								className="v2-mini-btn"
								disabled={
									busy || !dataset.review_complete || !!dataset.revoked_at
								}
								onClick={() =>
									void run(async () => {
										const blob = await downloadTrainingDataset(
											dataset.id,
											dataset.sha256,
										);
										const href = URL.createObjectURL(blob);
										const anchor = document.createElement("a");
										anchor.href = href;
										anchor.download = `${dataset.name}-v${dataset.version}.jsonl`;
										document.body.appendChild(anchor);
										anchor.click();
										anchor.remove();
										setTimeout(() => URL.revokeObjectURL(href), 60000);
										setNotice(
											"Exportação JSONL verificada por SHA-256. Proteja o arquivo com chmod 600 antes do treinamento local.",
										);
									})
								}
							>
								Exportar JSONL
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								disabled={
									busy ||
									!selectedBotID ||
									!dataset.review_complete ||
									!!dataset.revoked_at ||
									!runners.some(
										(runner) =>
											runner.status === "online" &&
											runner.capabilities?.training_available &&
											runner.capabilities?.training_evaluation_available,
									)
								}
								onClick={() => {
									const runner = runners.find(
										(item) =>
											item.status === "online" &&
											item.capabilities?.training_available &&
											item.capabilities?.training_evaluation_available,
									);
									if (!runner) return;
									if (
										!window.confirm(
											"Confirmar treinamento privado no runner MLX? Use somente dados com revisão humana independente e direitos de uso confirmados.",
										)
									)
										return;
									void run(async () => {
										const job = await createTrainingJob({
											dataset_id: dataset.id,
											runner_id: runner.id,
											bot_id: selectedBotID,
											request_key: newIdempotencyKey("training"),
											confirm: true,
										});
										await reload();
										setNotice(
											`Treinamento ${job.id} enfileirado no runner privado. O adaptador não será promovido automaticamente.`,
										);
									});
								}}
							>
								Treinar no MLX
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								disabled={busy || !!dataset.revoked_at}
								onClick={() => {
									if (
										!window.confirm(
											"Revogar permanentemente esta versão? Não poderá ser exportada novamente.",
										)
									)
										return;
									void run(async () => {
										await revokeTrainingDataset(dataset.id);
										await reload();
										setNotice("Versão revogada.");
									});
								}}
							>
								Revogar
							</button>
						</div>
					</div>
				))}
			</div>
			<div className="v2-card" style={{ gap: 8 }}>
				<div
					style={{
						display: "flex",
						gap: 8,
						justifyContent: "space-between",
						alignItems: "center",
						flexWrap: "wrap",
					}}
				>
					<strong>Treinamentos privados ({jobs.length})</strong>
					<span style={{ fontSize: 12, color: "var(--v2-muted)" }}>
						Máximo: 1 ativo e 2 execuções por workspace/24h.
					</span>
				</div>
				<label
					style={{
						display: "flex",
						flexDirection: "column",
						gap: 4,
						maxWidth: 420,
					}}
				>
					Bot alvo do próximo treinamento
					<select
						className="v2-select"
						value={selectedBotID}
						onChange={(event) => setSelectedBotID(event.target.value)}
					>
						{bots.length === 0 && <option value="">Nenhum bot ativo</option>}
						{bots.map((bot) => (
							<option key={bot.id} value={bot.id}>
								{bot.name} · @{bot.nickname}
							</option>
						))}
					</select>
				</label>
				{!runners.some(
					(runner) =>
						runner.status === "online" &&
						runner.capabilities?.training_available &&
						runner.capabilities?.training_evaluation_available,
				) && (
					<p style={{ margin: 0, color: "var(--v2-muted)" }}>
						Nenhum runner MLX privado está online e configurado. A exportação
						JSONL continua disponível.
					</p>
				)}
				{jobs.length === 0 && (
					<p style={{ margin: 0, color: "var(--v2-muted)" }}>
						Nenhum treinamento iniciado neste workspace.
					</p>
				)}
				{jobs.map((job) => (
					<div
						key={job.id}
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
							gap: 9,
							flexWrap: "wrap",
						}}
					>
						<div
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 3,
								minWidth: 0,
							}}
						>
							<strong>
								{job.id} · {job.status}
							</strong>
							<span style={{ fontSize: 12, color: "var(--v2-muted)" }}>
								Dataset {job.dataset_id} · {job.iterations} iterações · custo AI
								registrado: 0
							</span>
							{job.model_revision && (
								<span style={{ fontSize: 12, overflowWrap: "anywhere" }}>
									Modelo base: <code>{job.model_revision}</code>
								</span>
							)}
							{job.adapter_sha256 && (
								<span style={{ fontSize: 12, overflowWrap: "anywhere" }}>
									Adapter SHA-256: <code>{job.adapter_sha256}</code> · gerado,
									não promovido
								</span>
							)}
							{job.evaluation && (
								<span style={{ fontSize: 12 }}>
									Holdout ({job.evaluation.samples}): perda base{" "}
									{(job.evaluation.baseline_milli / 1000).toFixed(3)} · adapter{" "}
									{(job.evaluation.adapter_milli / 1000).toFixed(3)}
								</span>
							)}
							{job.status === "succeeded" && !job.evaluation && (
								<span style={{ fontSize: 12 }}>
									Avaliação holdout ausente; promoção bloqueada.
								</span>
							)}
							{job.error_code && (
								<span style={{ fontSize: 12 }}>Erro: {job.error_code}</span>
							)}
						</div>
						{job.status === "succeeded" &&
							!!job.evaluation &&
							job.evaluation.baseline_milli - job.evaluation.adapter_milli >=
								10 &&
							(job.evaluation.baseline_milli - job.evaluation.adapter_milli) *
								100 >=
								job.evaluation.baseline_milli &&
							!!job.bot_id &&
							!deployments.some(
								(item) =>
									item.training_job_id === job.id &&
									(item.status === "activating" || item.status === "active"),
							) && (
								<button
									type="button"
									className="v2-mini-btn"
									disabled={busy}
									onClick={() => {
										if (
											!window.confirm(
												"Promover este adapter para o bot associado? O serving ficará somente no runner privado e o rollback continuará disponível.",
											)
										)
											return;
										void run(async () => {
											if (!job.bot_id) return;
											await promoteTrainingJob(job.id, job.bot_id);
											await reload();
											setNotice(
												"Adapter promovido no runner privado. O binding anterior ficou preservado para rollback.",
											);
										});
									}}
								>
									Promover adapter
								</button>
							)}
						{(job.status === "queued" || job.status === "running") && (
							<button
								type="button"
								className="v2-mini-btn"
								disabled={busy}
								onClick={() => {
									if (!window.confirm("Cancelar este treinamento?")) return;
									void run(async () => {
										await cancelTrainingJob(job.id);
										await reload();
										setNotice("Treinamento cancelado.");
									});
								}}
							>
								Cancelar
							</button>
						)}
					</div>
				))}
			</div>
			<div className="v2-card" style={{ gap: 8 }}>
				<strong>Adapters promovidos ({deployments.length})</strong>
				{deployments.length === 0 && (
					<p style={{ margin: 0, color: "var(--v2-muted)" }}>
						Nenhum adapter foi promovido neste workspace.
					</p>
				)}
				{deployments.map((item) => (
					<div
						key={item.id}
						style={{
							display: "flex",
							justifyContent: "space-between",
							gap: 10,
							alignItems: "center",
							flexWrap: "wrap",
						}}
					>
						<div
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 3,
								minWidth: 0,
							}}
						>
							<strong>
								{item.id} · {item.status}
							</strong>
							<span style={{ fontSize: 12, color: "var(--v2-muted)" }}>
								Bot {item.bot_id} · job {item.training_job_id} · modelo lógico{" "}
								{item.model_id}
							</span>
							<span style={{ fontSize: 12, color: "var(--v2-muted)" }}>
								Serving privado em loopback; binding anterior preservado no
								deployment.
							</span>
							{item.error_code && (
								<span style={{ fontSize: 12 }}>Erro: {item.error_code}</span>
							)}
						</div>
						{item.status === "active" && (
							<button
								type="button"
								className="v2-mini-btn"
								disabled={busy}
								onClick={() => {
									if (
										!window.confirm(
											"Executar rollback e restaurar o provider/model/runner anteriores deste bot?",
										)
									)
										return;
									void run(async () => {
										await rollbackTrainingDeployment(item.id);
										await reload();
										setNotice(
											"Rollback concluído; binding anterior restaurado.",
										);
									});
								}}
							>
								Rollback
							</button>
						)}
					</div>
				))}
			</div>
		</div>
	);
}
