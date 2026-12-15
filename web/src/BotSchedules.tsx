import { useCallback, useEffect, useRef, useState } from "react";

type Schedule = {
	id: string;
	bot_id: string;
	title: string;
	objective: string;
	kind: string;
	timezone: string;
	local_time: string;
	weekday: number;
	once_at: string;
	status: string;
	revision: number;
	next_run_at: string | null;
	authorized_until: string;
	interval_minutes: number;
	days: number[];
	window_start: string;
	window_end: string;
	use_role: boolean;
	notify: string;
};
type Run = {
	id: string;
	schedule_id: string;
	root_id: string;
	status: string;
	due_at: string;
	created_at: string;
	completed_at: string | null;
};
type Data = { schedules: Schedule[]; runs: Run[] };
async function request<T>(
	path: string,
	body?: unknown,
	key?: string,
): Promise<T> {
	const r = await fetch(path, {
		method: body === undefined ? "GET" : "POST",
		credentials: "same-origin",
		cache: "no-store",
		headers:
			body === undefined
				? {}
				: {
						"Content-Type": "application/json",
						...(key ? { "Idempotency-Key": key } : {}),
					},
		body: body === undefined ? undefined : JSON.stringify(body),
	});
	const data = await r.json();
	if (!r.ok)
		throw new Error(
			data?.error?.message || "Não foi possível salvar a rotina.",
		);
	return data;
}
const status: Record<string, string> = {
	active: "Ativa",
	paused: "Pausada",
	auth_required: "Renovar autorização",
	completed: "Horário executado",
	running: "Em andamento",
	succeeded: "Execução concluída",
	failed: "Precisa de atenção",
	archived: "Arquivada",
};
const dayNames = [
	"Domingo",
	"Segunda-feira",
	"Terça-feira",
	"Quarta-feira",
	"Quinta-feira",
	"Sexta-feira",
	"Sábado",
];
const dayShort = ["Dom", "Seg", "Ter", "Qua", "Qui", "Sex", "Sáb"];
const allDays = [0, 1, 2, 3, 4, 5, 6];
const presets = [5, 15, 30, 60, 120, 240, 360, 720, 1440];
const intervalName = (minutes: number) =>
	minutes < 60
		? `${minutes} minutos`
		: minutes % 60
			? `${Math.floor(minutes / 60)}h ${minutes % 60}min`
			: minutes === 60
				? "1 hora"
				: `${minutes / 60} horas`;
const localDate = (date: Date) =>
	new Date(date.getTime() - date.getTimezoneOffset() * 60000)
		.toISOString()
		.slice(0, 16);
const defaults = (s: Schedule): Schedule => ({
	...s,
	interval_minutes: s.interval_minutes || 60,
	days: s.days?.length ? s.days : s.kind === "weekly" ? [s.weekday] : allDays,
	window_start: s.window_start || "",
	window_end: s.window_end || "",
	use_role: s.use_role || false,
	notify: s.notify || "always",
});
const fresh = (bot: string): Schedule => ({
	id: "",
	bot_id: bot,
	title: "",
	objective: "",
	kind: "interval",
	timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
	local_time: "09:00",
	weekday: 1,
	once_at: "",
	status: "active",
	revision: 0,
	next_run_at: null,
	authorized_until: "",
	interval_minutes: 60,
	days: allDays,
	window_start: "",
	window_end: "",
	use_role: true,
	notify: "always",
});
const timing = (s: Schedule, once: string) => ({
	kind: s.kind,
	timezone: s.timezone,
	local_time: s.local_time,
	weekday: s.weekday,
	once_at: s.kind === "once" ? new Date(once).toISOString() : "",
	interval_minutes: s.kind === "interval" ? s.interval_minutes : 0,
	days: s.kind === "once" ? [] : s.days,
	window_start: s.kind === "interval" ? s.window_start : "",
	window_end: s.kind === "interval" ? s.window_end : "",
});
const frequency = (s: Schedule) =>
	s.kind === "once"
		? "Uma vez"
		: s.kind === "interval"
			? `A cada ${intervalName(s.interval_minutes)}`
			: `Às ${s.local_time}`;
export function BotSchedules({
	botID,
	name,
	onConversation,
}: {
	botID: string;
	name: string;
	onConversation: () => void;
}) {
	const [data, setData] = useState<Data>({ schedules: [], runs: [] });
	const [edit, setEdit] = useState<Schedule | null>(null);
	const [once, setOnce] = useState(() =>
		localDate(new Date(Date.now() + 3600000)),
	);
	const [error, setError] = useState("");
	const [busy, setBusy] = useState(false);
	const [loaded, setLoaded] = useState(false);
	const [notice, setNotice] = useState("");
	const [customInterval, setCustomInterval] = useState(false);
	const [preview, setPreview] = useState<string[]>([]);
	const [previewError, setPreviewError] = useState("");
	const working = useRef(false);
	const saveRetry = useRef<{ body: string; key: string } | null>(null);
	const refresh = useCallback(async () => {
		const d = await request<Data>(
			"/api/schedules?bot=" + encodeURIComponent(botID),
		);
		setData({ schedules: d.schedules.map(defaults), runs: d.runs });
		setLoaded(true);
	}, [botID]);
	useEffect(() => {
		let alive = true;
		const load = () => {
			if (alive)
				void refresh().catch((e) => {
					if (alive) setError(e.message);
				});
		};
		load();
		const timer = setInterval(load, 5000);
		return () => {
			alive = false;
			clearInterval(timer);
		};
	}, [refresh]);
	let previewKey = "";
	try {
		if (edit) previewKey = JSON.stringify(timing(edit, once));
	} catch {}
	useEffect(() => {
		setPreview([]);
		setPreviewError("");
		if (!previewKey) return;
		let alive = true;
		const timer = setTimeout(() => {
			void request<{ next_runs: string[] }>(
				"/api/schedules/preview",
				JSON.parse(previewKey),
			)
				.then((d) => {
					if (alive) setPreview(d.next_runs);
				})
				.catch((e) => {
					if (alive) setPreviewError(e.message);
				});
		}, 350);
		return () => {
			alive = false;
			clearTimeout(timer);
		};
	}, [previewKey]);
	const act = async (fn: () => Promise<void>) => {
		if (working.current) return;
		working.current = true;
		setBusy(true);
		setError("");
		setNotice("");
		try {
			await fn();
			await refresh();
		} catch (e) {
			setError((e as Error).message);
		} finally {
			working.current = false;
			setBusy(false);
		}
	};
	const change = (s: Schedule, action: string) =>
		void act(async () => {
			await request(`/api/schedules/${s.id}/${action}`, {
				revision: s.revision,
			});
			setNotice(
				action === "pause"
					? "Rotina pausada. Uma execução já iniciada continua."
					: action === "archive"
						? "Rotina arquivada. O histórico foi preservado."
						: "Autorização atualizada e próximo horário agendado.",
			);
		});
	const date = (value: string | null, zone?: string) => {
		if (!value) return "—";
		try {
			return new Intl.DateTimeFormat("pt-BR", {
				dateStyle: "short",
				timeStyle: "short",
				timeZone: zone,
			}).format(new Date(value));
		} catch {
			return "—";
		}
	};
	const begin = (s: Schedule) => {
		setEdit(s);
		setCustomInterval(!presets.includes(s.interval_minutes));
		setError("");
		if (s.once_at) setOnce(localDate(new Date(s.once_at)));
	};
	const save = () =>
		void act(async () => {
			if (!edit) return;
			if (edit.kind !== "once" && !edit.days.length)
				throw new Error("Escolha pelo menos um dia da semana.");
			const payload = {
				id: edit.id,
				bot_id: edit.bot_id,
				title: edit.title,
				objective: edit.objective,
				revision: edit.revision,
				use_role: edit.use_role,
				notify: edit.notify,
				...timing(edit, once),
			};
			const serialized = JSON.stringify(payload);
			if (saveRetry.current?.body !== serialized)
				saveRetry.current = { body: serialized, key: crypto.randomUUID() };
			await request("/api/schedules", payload, saveRetry.current.key);
			saveRetry.current = null;
			setEdit(null);
			setNotice(
				"Rotina ativa. O bot vai trabalhar nos horários definidos, sem precisar de uma nova mensagem sua.",
			);
		});
	return (
		<section className="cb-schedules">
			<p className="cb-hint">
				Defina uma vez o que {name} deve cuidar. Ele acompanha a rotina,
				considera o trabalho anterior e volta a agir nos horários escolhidos,
				mesmo com a página fechada.
			</p>
			<button
				type="button"
				className="cw-primary-button"
				onClick={() => begin(fresh(botID))}
				disabled={busy}
			>
				＋ Nova rotina
			</button>
			{edit ? (
				<form
					className="cb-schedule-form"
					onSubmit={(e) => {
						e.preventDefault();
						save();
					}}
				>
					<h3>{edit.id ? "Editar rotina" : "Uma responsabilidade contínua"}</h3>
					<label>
						Nome da rotina
						<input
							autoFocus
							required
							maxLength={120}
							value={edit.title}
							onChange={(e) => setEdit({ ...edit, title: e.target.value })}
							placeholder="Cuidar da operação durante o dia"
						/>
					</label>
					<label>
						Como o bot deve trabalhar
						<select
							aria-label="Como o bot deve trabalhar"
							value={edit.use_role ? "role" : "objective"}
							onChange={(e) =>
								setEdit({ ...edit, use_role: e.target.value === "role" })
							}
						>
							<option value="role">Seguir suas responsabilidades</option>
							<option value="objective">Executar um objetivo específico</option>
						</select>
					</label>
					<p className="cb-hint">
						{edit.use_role
							? "Usa as instruções e a memória do bot para escolher o próximo passo dentro dos acessos concedidos."
							: "O objetivo fica salvo e orienta cada nova execução."}
					</p>
					<label>
						{edit.use_role
							? "Orientações adicionais (opcional)"
							: "Objetivo contínuo"}
						<textarea
							required={!edit.use_role}
							rows={4}
							maxLength={16000}
							value={edit.objective}
							onChange={(e) => setEdit({ ...edit, objective: e.target.value })}
							placeholder={
								edit.use_role
									? "Ex.: priorize pendências, verifique o que mudou e avise quando precisar de mim."
									: "Descreva a responsabilidade, as fontes e o resultado esperado."
							}
						/>
					</label>
					<label>
						Frequência
						<select
							aria-label="Frequência"
							value={edit.kind}
							onChange={(e) =>
								setEdit({
									...edit,
									kind: e.target.value,
									days: e.target.value === "weekly" ? [1, 2, 3, 4, 5] : allDays,
								})
							}
						>
							<option value="interval">A cada intervalo</option>
							<option value="daily">Todos os dias em um horário</option>
							<option value="weekly">Dias da semana em um horário</option>
							<option value="once">Uma vez</option>
						</select>
					</label>
					{edit.kind === "once" ? (
						<label>
							Data e hora · {Intl.DateTimeFormat().resolvedOptions().timeZone}
							<input
								type="datetime-local"
								required
								min={localDate(new Date())}
								value={once}
								onChange={(e) => setOnce(e.target.value)}
							/>
						</label>
					) : (
						<>
							{edit.kind === "interval" ? (
								<>
									<label>
										Repetir a cada
										<select
											aria-label="Repetir a cada"
											value={
												customInterval
													? "custom"
													: String(edit.interval_minutes)
											}
											onChange={(e) => {
												setCustomInterval(e.target.value === "custom");
												if (e.target.value !== "custom")
													setEdit({
														...edit,
														interval_minutes: Number(e.target.value),
													});
											}}
										>
											{presets.map((n) => (
												<option key={n} value={n}>
													{intervalName(n)}
												</option>
											))}
											<option value="custom">Intervalo personalizado</option>
										</select>
									</label>
									{customInterval ? (
										<label>
											Intervalo em minutos
											<input
												required
												type="number"
												min={5}
												max={1440}
												step={1}
												value={edit.interval_minutes}
												onChange={(e) =>
													setEdit({
														...edit,
														interval_minutes: Number(e.target.value),
													})
												}
											/>
										</label>
									) : null}
								</>
							) : (
								<label>
									Horário
									<input
										required
										type="time"
										value={edit.local_time}
										onChange={(e) =>
											setEdit({ ...edit, local_time: e.target.value })
										}
									/>
								</label>
							)}
							{edit.kind !== "daily" ? (
								<fieldset className="cb-routine-days">
									<legend>Dias de trabalho</legend>
									<div>
										{allDays.map((day) => (
											<label
												key={day}
												className={edit.days.includes(day) ? "is-selected" : ""}
											>
												<input
													type="checkbox"
													aria-label={dayNames[day]}
													checked={edit.days.includes(day)}
													onChange={(e) =>
														setEdit({
															...edit,
															days: e.target.checked
																? [...edit.days, day].sort()
																: edit.days.filter((d) => d !== day),
														})
													}
												/>
												<span>{dayShort[day]}</span>
											</label>
										))}
									</div>
									<button
										type="button"
										onClick={() => setEdit({ ...edit, days: [1, 2, 3, 4, 5] })}
									>
										Dias úteis
									</button>
									<button
										type="button"
										onClick={() => setEdit({ ...edit, days: allDays })}
									>
										Todos os dias
									</button>
								</fieldset>
							) : null}
							{edit.kind === "interval" ? (
								<>
									<label className="cb-check cb-routine-window">
										<input
											type="checkbox"
											checked={!!edit.window_start}
											onChange={(e) =>
												setEdit({
													...edit,
													window_start: e.target.checked ? "09:00" : "",
													window_end: e.target.checked ? "18:00" : "",
												})
											}
										/>
										Definir período de funcionamento
									</label>
									{edit.window_start ? (
										<div className="cb-schedule-time">
											<label>
												Das
												<input
													required
													type="time"
													value={edit.window_start}
													onChange={(e) =>
														setEdit({ ...edit, window_start: e.target.value })
													}
												/>
											</label>
											<label>
												Até
												<input
													required
													type="time"
													value={edit.window_end}
													onChange={(e) =>
														setEdit({ ...edit, window_end: e.target.value })
													}
												/>
											</label>
										</div>
									) : null}
									<p className="cb-hint">
										{edit.window_start
											? "Os intervalos começam na abertura do período. Um horário final menor que o inicial termina no dia seguinte."
											: "Funciona ao longo de todo o dia. Os intervalos são contados a partir da meia-noite no fuso escolhido."}{" "}
										Execuções em andamento podem terminar após o período.
									</p>
								</>
							) : null}
							<label>
								Fuso horário
								<input
									required
									list="schedule-timezones"
									value={edit.timezone}
									onChange={(e) =>
										setEdit({ ...edit, timezone: e.target.value })
									}
								/>
								<datalist id="schedule-timezones">
									{[
										"Europe/London",
										"America/Sao_Paulo",
										"America/Manaus",
										"America/New_York",
										"Europe/Lisbon",
										"UTC",
									].map((v) => (
										<option key={v} value={v} />
									))}
								</datalist>
							</label>
						</>
					)}
					{preview.length ? (
						<div className="cb-routine-preview" aria-live="polite">
							<strong>Próximas execuções</strong>
							{preview.map((t) => (
								<span key={t}>
									{date(t, edit.kind === "once" ? undefined : edit.timezone)}
								</span>
							))}
						</div>
					) : previewError ? (
						<p className="cb-hint" role="status">
							{previewError}
						</p>
					) : null}
					<label>
						Atualizações do Ciatto
						<select
							aria-label="Atualizações do Ciatto"
							value={edit.notify}
							onChange={(e) => setEdit({ ...edit, notify: e.target.value })}
						>
							<option value="always">Acompanhar início e resultados</option>
							<option value="errors">Avisar somente falhas técnicas</option>
						</select>
					</label>
					<p className="cb-hint">
						O bot usa somente seus acessos concedidos. A conexão é renovada
						automaticamente enquanto a autorização for válida; sair da conta
						revoga esse acesso.
					</p>
					<div className="cb-schedule-actions">
						<button
							type="submit"
							className="cw-primary-button"
							disabled={
								busy ||
								!preview.length ||
								(edit.kind !== "once" && !edit.days.length)
							}
						>
							Salvar rotina
						</button>
						<button type="button" onClick={() => setEdit(null)} disabled={busy}>
							Cancelar
						</button>
					</div>
				</form>
			) : null}
			{error ? (
				<p className="cb-error" role="alert">
					{error}
				</p>
			) : null}
			{notice ? (
				<p className="cb-hint" role="status">
					{notice}
				</p>
			) : null}
			{!loaded ? (
				<p className="cb-hint">
					{error
						? "Não foi possível carregar as rotinas."
						: "Carregando rotinas…"}
				</p>
			) : !data.schedules.length && !edit ? (
				<div className="cb-schedule-empty">
					<h3>Uma rotina para {name}</h3>
					<p>
						Defina o ritmo. O bot cuida do trabalho e o Ciatto mantém você
						informado.
					</p>
				</div>
			) : null}
			<div className="cb-schedule-list">
				{data.schedules.map((s) => (
					<article key={s.id} className="cb-schedule-row">
						<div className="cb-schedule-heading">
							<strong>{s.title}</strong>
							<span data-status={s.status}>{status[s.status]}</span>
						</div>
						{s.use_role ? (
							<p className="cb-routine-role">
								Segue as responsabilidades de {name}
							</p>
						) : null}
						{s.objective ? <p>{s.objective}</p> : null}
						<small>
							{frequency(s)}
							{s.kind !== "once"
								? ` · ${s.days.length === 7 ? "Todos os dias" : s.days.map((d) => dayShort[d]).join(", ")}`
								: ""}
						</small>
						<small>
							{s.window_start ? `${s.window_start}–${s.window_end} · ` : ""}
							{s.timezone}
						</small>
						{s.next_run_at ? (
							<small>
								Próxima: {date(s.next_run_at, s.timezone)}
								{s.status !== "active" ? " · aguardando retomada" : ""}
							</small>
						) : null}
						<small>
							{s.notify === "errors"
								? "Ciatto avisa sobre falhas técnicas"
								: "Ciatto acompanha início e resultados"}{" "}
							· Autorização até {date(s.authorized_until)}.
						</small>
						<div className="cb-schedule-actions">
							<button
								type="button"
								disabled={busy}
								onClick={() => begin({ ...s })}
							>
								Editar
							</button>
							{s.status === "active" ? (
								<button
									type="button"
									disabled={busy}
									onClick={() => change(s, "pause")}
								>
									Pausar
								</button>
							) : s.status !== "completed" ? (
								<button
									type="button"
									disabled={busy}
									onClick={() => change(s, "resume")}
								>
									{s.status === "auth_required"
										? "Renovar e retomar"
										: "Retomar"}
								</button>
							) : null}
							{s.status === "active" ? (
								<button
									type="button"
									disabled={busy}
									onClick={() => change(s, "renew")}
								>
									Renovar acesso
								</button>
							) : null}
							<button
								type="button"
								disabled={busy}
								onClick={() => change(s, "archive")}
							>
								Arquivar
							</button>
						</div>
					</article>
				))}
			</div>
			{data.runs.length ? (
				<>
					<h3>Histórico de execuções</h3>
					<p className="cb-hint">
						Consulte os resultados para ver entregas e possíveis bloqueios. Cada
						execução considera o registro anterior do próprio bot.
					</p>
					{data.runs.map((r) => (
						<div className="cb-schedule-history" key={r.id}>
							<strong>
								{data.schedules.find((s) => s.id === r.schedule_id)?.title ||
									"Rotina arquivada"}
							</strong>
							<small>
								{status[r.status]} · {date(r.created_at)}
							</small>
						</div>
					))}
					<button
						type="button"
						className="cb-schedule-result"
						onClick={onConversation}
					>
						Ver atualizações do Ciatto →
					</button>
				</>
			) : null}
		</section>
	);
}
