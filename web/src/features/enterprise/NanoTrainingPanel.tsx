import { useCallback, useEffect, useRef, useState } from "react";
import {
	apiGet,
	apiPost,
	downloadNanoModel,
	newIdempotencyKey,
} from "../../api";
import type { RunnerNode } from "../../types";

type Job = {
	id: string;
	runner_id: string;
	status: "queued" | "running" | "failed" | "succeeded";
	assignment: {
		arch: string;
		params: number;
		epochs: number;
		seed: number;
		dataset_sha256: string;
	};
	result?: {
		accuracy: number;
		f1: number;
		challenge_accuracy: number;
		bytes: number;
		model_sha256: string;
	};
};
type Registry = {
	jobs: Job[];
	versions: { revision: number; job_id: string; action: string }[];
};
const labels = {
	queued: "Na fila",
	running: "Em treino",
	failed: "Falhou",
	succeeded: "Concluído",
};
const row = {
	display: "flex",
	flexWrap: "wrap",
	gap: 10,
	alignItems: "center",
} as const;
const pct = (n: number) =>
	n.toLocaleString("pt-BR", { style: "percent", maximumFractionDigits: 1 });
const message = (e: unknown) =>
	e instanceof Error ? e.message : "Não foi possível acessar os treinos Nano.";

export function NanoTrainingPanel({ runners }: { runners: RunnerNode[] }) {
	const datasets = [
		...new Set(
			runners
				.filter((r) => r.status === "online" && r.capabilities?.nano_available)
				.map((r) => r.capabilities?.nano_dataset_sha256)
				.filter((v): v is string => !!v && /^[0-9a-f]{64}$/.test(v)),
		),
	];
	const [state, setState] = useState<Registry>({ jobs: [], versions: [] });
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const request = useRef<{ payload: string; key: string } | null>(null);
	const generation = useRef(0);
	const refresh = useCallback(async () => {
		const n = ++generation.current;
		try {
			const result = await apiGet<Registry>("/api/nano-jobs");
			if (n === generation.current)
				setState({ jobs: result.jobs ?? [], versions: result.versions ?? [] });
		} catch (e) {
			if (n === generation.current) setError(message(e));
		}
	}, []);
	const active = state.jobs.some(
		(j) => j.status === "running" || j.status === "queued",
	);
	useEffect(() => {
		void refresh();
		return () => {
			generation.current++;
		};
	}, [refresh]);
	useEffect(() => {
		if (!active || busy) return;
		const timer = window.setInterval(() => {
			if (!document.hidden) void refresh();
		}, 4000);
		return () => window.clearInterval(timer);
	}, [active, busy, refresh]);
	if (!datasets.length && !state.jobs.length) return null;
	const current = state.versions[0];
	const act = async (fn: () => Promise<void>) => {
		if (busy) return;
		setBusy(true);
		setError("");
		try {
			await fn();
		} catch (e) {
			setError(message(e));
		} finally {
			await refresh();
			setBusy(false);
		}
	};
	const change = (id?: string) =>
		void act(async () => {
			await apiPost(
				id
					? `/api/nano-jobs/${encodeURIComponent(id)}/promote`
					: "/api/nano-rollback",
				{ revision: current?.revision ?? 0 },
			);
		});
	return (
		<section
			className="v2-card"
			style={{ gap: 12, overflowWrap: "anywhere" }}
			aria-label="AgentBot Nano"
		>
			<div style={row}>
				<strong>AgentBot Nano</strong>
				<button
					type="button"
					className="v2-mini-btn"
					disabled={busy}
					onClick={() => {
						setError("");
						void refresh();
					}}
				>
					Atualizar treinos
				</button>
			</div>
			<small>
				O runner privado usa um conjunto local identificado por SHA-256. A
				promoção define a versão ativa no registro do workspace. O modelo apenas
				sugere intenções.
			</small>
			{error && (
				<div className="v2-toast err" role="alert">
					{error}
				</div>
			)}
			{datasets.length > 0 ? (
				<form
					style={row}
					onSubmit={(e) => {
						e.preventDefault();
						const form = new FormData(e.currentTarget);
						const input = {
							dataset_sha256: form.get("dataset"),
							arch: form.get("arch"),
							params: Number(form.get("params")),
							epochs: Number(form.get("epochs")),
							seed: Number(form.get("seed")),
						};
						const payload = JSON.stringify(input);
						void act(async () => {
							if (request.current?.payload !== payload)
								request.current = { payload, key: newIdempotencyKey("nano") };
							await apiPost("/api/nano-jobs", {
								...input,
								request_key: request.current.key,
								confirm: true,
							});
							request.current = null;
						});
					}}
				>
					<label style={{ minWidth: 0 }}>
						Dataset local
						<select
							name="dataset"
							className="v2-select"
							style={{ maxWidth: "100%" }}
						>
							{datasets.map((d) => (
								<option key={d} value={d} title={d}>
									{d.slice(0, 16)}…
								</option>
							))}
						</select>
					</label>
					<label>
						Arquitetura
						<select name="arch" className="v2-select">
							<option value="mlp">MLP</option>
							<option value="fasttext">fastText</option>
							<option value="hybrid">Híbrido</option>
						</select>
					</label>
					<label>
						Parâmetros
						<select name="params" className="v2-select">
							<option value="100000">100 mil</option>
							<option value="500000">500 mil</option>
						</select>
					</label>
					<label>
						Épocas
						<input
							className="v2-input"
							name="epochs"
							type="number"
							required
							min={1}
							max={5}
							defaultValue={3}
							style={{ width: 64 }}
						/>
					</label>
					<label>
						Seed
						<input
							className="v2-input"
							name="seed"
							type="number"
							required
							min={0}
							max={2147483647}
							defaultValue={42}
							style={{ width: 104 }}
						/>
					</label>
					<button
						type="submit"
						className="v2-mini-btn"
						disabled={busy || active}
					>
						Iniciar treino Nano
					</button>
				</form>
			) : (
				<small>Nenhum runner Nano online com dataset disponível.</small>
			)}
			{current && (
				<div style={row}>
					<strong>Versão ativa · {current.revision}</strong>
					<code>{current.job_id}</code>
					{state.versions[1] && (
						<button
							type="button"
							className="v2-mini-btn"
							disabled={busy}
							onClick={() => change()}
						>
							Restaurar versão {state.versions[1].revision}
						</button>
					)}
				</div>
			)}
			{state.jobs.map((j) => (
				<div className="v2-card" key={j.id} style={{ gap: 8 }}>
					<div style={row}>
						<strong>
							{j.assignment.arch.toUpperCase()} ·{" "}
							{j.assignment.params.toLocaleString("pt-BR")} parâmetros
						</strong>
						<span>{labels[j.status]}</span>
						<code>{j.id}</code>
					</div>
					<small>
						Runner{" "}
						{runners.find((r) => r.id === j.runner_id)?.name || j.runner_id} ·{" "}
						{j.assignment.epochs} épocas · Seed {j.assignment.seed} · Dataset{" "}
						{j.assignment.dataset_sha256.slice(0, 16)}…
					</small>
					{j.status === "succeeded" && j.result && (
						<>
							<div style={row}>
								Acerto {pct(j.result.accuracy)} · F1 {j.result.f1.toFixed(3)} ·
								Desafios {pct(j.result.challenge_accuracy)} ·{" "}
								{j.result.bytes.toLocaleString("pt-BR")} bytes
							</div>
							<small>SHA-256 · {j.result.model_sha256}</small>
							<div style={row}>
								<button
									type="button"
									className="v2-mini-btn"
									disabled={busy}
									onClick={() =>
										void act(async () => {
											if (!j.result) return;
											const blob = await downloadNanoModel(
												j.id,
												j.result.model_sha256,
											);
											const link = document.createElement("a");
											link.href = URL.createObjectURL(blob);
											link.download = `${j.id}-int4.nano`;
											link.click();
											window.setTimeout(
												() => URL.revokeObjectURL(link.href),
												30000,
											);
										})
									}
								>
									Baixar INT4
								</button>
								{current?.job_id !== j.id && (
									<button
										type="button"
										className="v2-mini-btn"
										disabled={busy}
										onClick={() => change(j.id)}
									>
										Promover no registro
									</button>
								)}
							</div>
						</>
					)}
				</div>
			))}
		</section>
	);
}
