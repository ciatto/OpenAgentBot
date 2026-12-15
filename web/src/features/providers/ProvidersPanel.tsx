import { useEffect, useId, useState } from "react";
import {
	deleteProviderAccount,
	diagnoseProvider,
	fetchProvidersCatalogV3,
	installCodexCLI,
	installProviderRuntime,
	saveProviderAccount,
	saveProviderSettings,
	signInProviderAccount,
	switchProviderRuntime,
	testProviderAccount,
} from "../../api";
import { safeLinkHref } from "../../primitives";
import type {
	ProviderAccount,
	ProviderAdapterSpec,
	ProviderCatalog,
	ProviderDiagnostics,
} from "../../types";

const PROVIDER_META: Array<{
	id: string;
	title: string;
	subtitle: string;
	defaultAuth: string;
	managedCLI?: boolean;
}> = [
	{
		id: "codex",
		title: "OpenAI Codex CLI",
		subtitle: "app-server JSON-RPC · GPT-5.3 / Spark",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "claude",
		title: "Anthropic Claude Code",
		subtitle: "stream-json · Opus / Sonnet / Haiku",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "antigravity",
		title: "Gemini (Antigravity CLI)",
		subtitle: "agy acp · Gemini & Claude orchestrators",
		defaultAuth: "oauth",
		managedCLI: true,
	},
	{
		id: "grok",
		title: "Grok CLI (xAI)",
		subtitle: "grok acp · Grok 4 / Code Fast",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "opencode",
		title: "OpenCode CLI",
		subtitle: "opencode acp · Multi-model agent CLI",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "cursor",
		title: "Cursor CLI (cursor-agent)",
		subtitle: "cursor-agent acp · Composer 2",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "cline",
		title: "Cline CLI",
		subtitle: "cline acp · Terminal/File Agent",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "kimi",
		title: "Kimi Code CLI",
		subtitle: "kimi acp · Moonshot Kimi K2.5",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "devin",
		title: "Devin CLI",
		subtitle: "devin acp · Autonomous SWE runtime",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "copilot",
		title: "GitHub Copilot CLI",
		subtitle: "copilot --acp · Copilot Enterprise",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "mistral",
		title: "Mistral Vibe CLI",
		subtitle: "vibe acp · Devstral & Mistral Large",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "hermes",
		title: "Hermes Agent CLI",
		subtitle: "hermes acp · Nous Hermes 4",
		defaultAuth: "cli",
		managedCLI: true,
	},
	{
		id: "ciatto_ai",
		title: "Ciatto AI Gateway",
		subtitle: "Provedor gerenciado na nuvem Ciatto",
		defaultAuth: "service",
	},
	{
		id: "openai_compat",
		title: "OpenAI Compatível / Local",
		subtitle: "Ollama, LM Studio, vLLM ou OpenAI API",
		defaultAuth: "endpoint",
	},
	{
		id: "custom_acp",
		title: "Agente ACP Personalizado",
		subtitle: "Qualquer CLI compatível com Agent Client Protocol",
		defaultAuth: "cli",
	},
];

export function ProvidersPanel({
	catalog,
	onRefresh,
}: {
	catalog: ProviderCatalog;
	onRefresh: () => Promise<void>;
}) {
	const settingsId = useId();
	// Cloud mode historically returned detections:null because it runs without
	// a local CLI manager. API data is untrusted at runtime despite TS types.
	const safeDetections = Array.isArray(catalog?.detections) ? catalog.detections : [];
	const safeAccounts = Array.isArray(catalog?.accounts) ? catalog.accounts : [];
	const safeModels =
		catalog?.models && typeof catalog.models === "object" && !Array.isArray(catalog.models)
			? catalog.models
			: {};

	const [busyKey, setBusyKey] = useState("");
	const [message, setMessage] = useState("");
	const [error, setError] = useState("");
	const [adapters, setAdapters] = useState<ProviderAdapterSpec[]>([]);
	const [runtimes, setRuntimes] = useState<
		Record<
			string,
			{
				active_version?: string;
				installed_versions?: string[];
				provider_settings?: Record<string, unknown>;
			}
		>
	>({});
	const [diagByProvider, setDiagByProvider] = useState<
		Record<string, ProviderDiagnostics>
	>({});
	const [versionInput, setVersionInput] = useState<Record<string, string>>({});
	const [settingsOpenFor, setSettingsOpenFor] = useState<string | null>(null);
	const [settingsDraft, setSettingsDraft] = useState<Record<string, string>>(
		{},
	);

	const [signInPrompt, setSignInPrompt] = useState<{
		providerId: string;
		accountId: string;
		authUrl?: string;
		userCode?: string;
		instructions?: string;
	} | null>(null);
	const [addingFor, setAddingFor] = useState<string | null>(null);
	const [form, setForm] = useState({
		label: "",
		auth_method: "cli",
		api_key: "",
		endpoint_url: "",
		command: "",
		args: "",
		priority: 1,
	});

	useEffect(() => {
		void fetchProvidersCatalogV3()
			.then((v3) => {
				if (Array.isArray(v3.adapters)) setAdapters(v3.adapters);
				if (
					v3.runtimes &&
					typeof v3.runtimes === "object" &&
					!Array.isArray(v3.runtimes)
				) {
					setRuntimes(v3.runtimes);
				}
			})
			.catch(() => {});
	}, [catalog]);

	const runAction = async (key: string, fn: () => Promise<void>) => {
		setBusyKey(key);
		setError("");
		setMessage("");
		try {
			await fn();
			await onRefresh();
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Falha na operação de provedor.",
			);
		} finally {
			setBusyKey("");
		}
	};

	const handleInstallCodex = () =>
		runAction("install_codex", async () => {
			const res = await installCodexCLI();
			setMessage(
				`Codex CLI instalado (${res.version || "ok"}) em ${res.binary_path}`,
			);
		});

	const handleInstallIsolated = (providerId: string) =>
		runAction(`runtime_install_${providerId}`, async () => {
			const res = await installProviderRuntime(
				providerId,
				versionInput[providerId] || "",
			);
			setMessage(
				`${providerId} v${res.version} instalado isoladamente em ${res.binary_path || "runtimes/"}`,
			);
		});

	const handleSwitchVersion = (providerId: string, ver: string) =>
		runAction(`runtime_switch_${providerId}`, async () => {
			await switchProviderRuntime(providerId, ver);
			setMessage(`${providerId} alternado para versão isolada ${ver}.`);
		});

	const handleDiagnose = (providerId: string) =>
		runAction(`diag_${providerId}`, async () => {
			const res = await diagnoseProvider(providerId);
			setDiagByProvider((prev) => ({ ...prev, [providerId]: res.diagnostics }));
			setMessage(
				`Diagnóstico de ${providerId} concluído (${res.diagnostics.latency_ms}ms).`,
			);
		});

	const handleTest = (acct: ProviderAccount) =>
		runAction(`test_${acct.provider_id}_${acct.id}`, async () => {
			const res = await testProviderAccount(acct.provider_id, acct.id);
			if (res.error) {
				setError(`${acct.label}: ${res.error}`);
			} else if (res.status?.logged_in) {
				setMessage(
					`${acct.label}: conectado (${res.status.email || res.status.auth_method || "pronto"})`,
				);
			} else {
				setMessage(`${acct.label}: aguardando autenticação.`);
			}
		});

	const handleSignIn = (acct: ProviderAccount, method?: string) =>
		runAction(`signin_${acct.provider_id}_${acct.id}`, async () => {
			const res = await signInProviderAccount(acct.provider_id, acct.id, {
				method: method || acct.auth_method,
			});
			if (res.auth_url || res.user_code || res.instructions) {
				setSignInPrompt({
					providerId: acct.provider_id,
					accountId: acct.id,
					authUrl: res.auth_url,
					userCode: res.user_code,
					instructions: res.instructions || res.message,
				});
			}
			setMessage(
				res.message ||
					(res.completed
						? `Login concluído para ${acct.label}`
						: `Siga as instruções para autenticar ${acct.label}.`),
			);
		});

	const handleDelete = (acct: ProviderAccount) =>
		runAction(`del_${acct.provider_id}_${acct.id}`, async () => {
			await deleteProviderAccount(acct.provider_id, acct.id);
			setMessage(`Conta "${acct.label}" removida.`);
		});

	const handleAddAccount = async (e: React.FormEvent, providerId: string) => {
		e.preventDefault();
		if (!form.label.trim()) return;
		await runAction(`add_${providerId}`, async () => {
			await saveProviderAccount(providerId, {
				label: form.label.trim(),
				auth_method: form.auth_method,
				api_key: form.api_key.trim() || undefined,
				endpoint_url: form.endpoint_url.trim() || undefined,
				command: form.command.trim() || undefined,
				args: form.args
					.split(" ")
					.map((s) => s.trim())
					.filter(Boolean),
				priority: Number(form.priority) || 0,
				enabled: true,
			});
			setAddingFor(null);
			setForm({
				label: "",
				auth_method: "cli",
				api_key: "",
				endpoint_url: "",
				command: "",
				args: "",
				priority: 1,
			});
			setMessage("Conta adicionada com sucesso.");
		});
	};

	return (
		<div className="v2-page">
			<div className="v2-page-inner">
				<div
					style={{
						display: "flex",
						flexWrap: "wrap",
						alignItems: "center",
						justifyContent: "space-between",
						gap: 12,
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>Contas e provedores</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							{catalog.mode === "cloud"
								? "Gerencie suas contas conectadas e autorize novos provedores."
								: "Runtimes isolados por versão, diagnósticos de sessão e gestão de contas."}
						</p>
					</div>
					<button
						type="button"
						className="v2-icon-btn"
						onClick={() => void onRefresh()}
					>
						{catalog.mode === "cloud" ? "↻ Atualizar contas" : "↻ Redetectar CLIs locais"}
					</button>
				</div>

				{error && <div className="v2-toast err">{error}</div>}
				{message && <div className="v2-toast">{message}</div>}

				{signInPrompt && (
					<div className="v2-card" style={{ borderColor: "var(--v2-accent)" }}>
						<div
							style={{
								display: "flex",
								justifyContent: "space-between",
								alignItems: "center",
							}}
						>
							<strong>
								Autenticação pendente ({signInPrompt.providerId} /{" "}
								{signInPrompt.accountId})
							</strong>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => setSignInPrompt(null)}
							>
								×
							</button>
						</div>
						{signInPrompt.userCode && (
							<div>
								Código de dispositivo:{" "}
								<code className="v2-badge ok">{signInPrompt.userCode}</code>
							</div>
						)}
						{signInPrompt.authUrl && safeLinkHref(signInPrompt.authUrl) && (
							<div>
								<a
									href={safeLinkHref(signInPrompt.authUrl)!}
									target="_blank"
									rel="noopener noreferrer"
									className="v2-icon-btn primary"
								>
									Abrir link de login ↗
								</a>
							</div>
						)}
						{signInPrompt.instructions && (
							<div style={{ fontSize: 12.5, color: "var(--v2-text-soft)" }}>
								{signInPrompt.instructions}
							</div>
						)}
					</div>
				)}

				<div className="v2-grid-cards">
					{PROVIDER_META.map((meta) => {
						const det = safeDetections.find(
							(d) => d.provider_id === meta.id,
						);
						const accts = safeAccounts.filter(
							(a) => a.provider_id === meta.id,
						);
						const models = Array.isArray(safeModels[meta.id]) ? safeModels[meta.id] : [];
						const adapter = adapters.find((a) => a.provider_id === meta.id);
						const rt = runtimes[meta.id];
						const diag = diagByProvider[meta.id];

						return (
							<section
								key={meta.id}
								className="v2-card"
								data-provider={meta.id}
							>
								<div
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "flex-start",
										gap: 8,
									}}
								>
									<div>
										<h3>{meta.title}</h3>
										<div
											style={{
												fontSize: 12,
												color: "var(--v2-muted)",
												marginTop: 2,
											}}
										>
											{meta.subtitle}
										</div>
									</div>
									<span
										className={`v2-badge ${det?.logged_in ? "ok" : det?.installed ? "warn" : ""}`}
									>
										{det?.logged_in
											? `Logado${det.version ? ` · ${det.version}` : ""}`
											: det?.installed
												? `Instalado${det.version ? ` · ${det.version}` : ""}`
												: meta.id === "ciatto_ai"
													? "Cloud"
													: "Não detectado"}
									</span>
								</div>

								{det?.binary_path && (
									<div
										style={{
											fontSize: 11,
											color: "var(--v2-muted)",
											overflowWrap: "anywhere",
										}}
									>
										Binário: <code>{det.binary_path}</code>
									</div>
								)}

								{meta.managedCLI && catalog.mode !== "cloud" && (
									<div
										style={{
											display: "flex",
											flexWrap: "wrap",
											gap: 6,
											alignItems: "center",
										}}
									>
										{meta.id === "codex" && !det?.installed && (
											<button
												type="button"
												className="v2-icon-btn primary"
												disabled={busyKey === "install_codex"}
												onClick={handleInstallCodex}
											>
												{busyKey === "install_codex"
													? "Instalando…"
													: "⬇ Instalar Codex CLI"}
											</button>
										)}
										<input
											className="v2-input"
											style={{ maxWidth: 96, padding: "4px 8px", fontSize: 11 }}
											placeholder="versão"
											value={versionInput[meta.id] || ""}
											onChange={(e) =>
												setVersionInput((prev) => ({
													...prev,
													[meta.id]: e.target.value,
												}))
											}
										/>
										<button
											type="button"
											className="v2-mini-btn"
											disabled={busyKey === `runtime_install_${meta.id}`}
											onClick={() => handleInstallIsolated(meta.id)}
										>
											Instalar/Atualizar Isolado
										</button>
										<button
											type="button"
											className="v2-mini-btn"
											disabled={busyKey === `diag_${meta.id}`}
											onClick={() => handleDiagnose(meta.id)}
										>
											Diagnóstico
										</button>
										{adapter?.settings_schema &&
											adapter.settings_schema.length > 0 && (
												<button
													type="button"
													className="v2-mini-btn"
													onClick={() => {
														if (settingsOpenFor === meta.id) {
															setSettingsOpenFor(null);
														} else {
															const init: Record<string, string> = {};
															for (const f of adapter.settings_schema || []) {
																init[f.key] = String(
																	rt?.provider_settings?.[f.key] ??
																		f.default ??
																		"",
																);
															}
															setSettingsDraft(init);
															setSettingsOpenFor(meta.id);
														}
													}}
												>
													Configurar CLI
												</button>
											)}
									</div>
								)}

								{rt?.installed_versions && rt.installed_versions.length > 0 && (
									<div
										style={{
											display: "flex",
											gap: 4,
											flexWrap: "wrap",
											fontSize: 11,
										}}
									>
										<span>Versões isoladas:</span>
										{rt.installed_versions.map((v) => (
											<button
												key={v}
												type="button"
												className={`v2-mini-btn ${rt.active_version === v ? "v2-btn-primary" : ""}`}
												onClick={() => void handleSwitchVersion(meta.id, v)}
											>
												{v}
											</button>
										))}
									</div>
								)}

								{diag && (
									<div
										style={{
											padding: 8,
											borderRadius: 8,
											background: "var(--v2-surface-2)",
											fontSize: 11.5,
										}}
									>
										<div>
											<strong>Diagnóstico:</strong> Auth{" "}
											{diag.auth_valid ? "OK" : "Pendente"} · Recovery{" "}
											{diag.session_recovery_supported ? "Suportado" : "N/A"} ·{" "}
											{diag.latency_ms}ms
										</div>
										{diag.warnings && diag.warnings.length > 0 && (
											<div style={{ color: "#f59e0b", marginTop: 2 }}>
												{diag.warnings.join(" · ")}
											</div>
										)}
									</div>
								)}

								{settingsOpenFor === meta.id && adapter?.settings_schema && (
									<div
										style={{
											padding: 8,
											borderRadius: 8,
											background: "var(--v2-surface-2)",
											display: "flex",
											flexDirection: "column",
											gap: 6,
										}}
									>
										<strong style={{ fontSize: 12 }}>
											Configurações específicas ({meta.id})
										</strong>
										{adapter.settings_schema.map((field) => (
											<label
												htmlFor={settingsId + "-" + meta.id + "-" + field.key}
												key={field.key}
												style={{
													fontSize: 11.5,
													display: "flex",
													flexDirection: "column",
													gap: 2,
												}}
											>
												{field.label}
												{field.kind === "select" && field.options ? (
													<select
														id={settingsId + "-" + meta.id + "-" + field.key}
														className="v2-select"
														value={
															settingsDraft[field.key] ?? field.default ?? ""
														}
														onChange={(e) =>
															setSettingsDraft((prev) => ({
																...prev,
																[field.key]: e.target.value,
															}))
														}
													>
														{field.options.map((opt) => (
															<option key={opt} value={opt}>
																{opt}
															</option>
														))}
													</select>
												) : (
													<input
														id={settingsId + "-" + meta.id + "-" + field.key}
														className="v2-input"
														value={
															settingsDraft[field.key] ?? field.default ?? ""
														}
														onChange={(e) =>
															setSettingsDraft((prev) => ({
																...prev,
																[field.key]: e.target.value,
															}))
														}
													/>
												)}
											</label>
										))}
										<button
											type="button"
											className="v2-mini-btn v2-btn-primary"
											onClick={() =>
												void runAction(`save_settings_${meta.id}`, async () => {
													await saveProviderSettings(meta.id, settingsDraft);
													setSettingsOpenFor(null);
													setMessage(`Configurações de ${meta.id} salvas.`);
												})
											}
										>
											Salvar Configurações
										</button>
									</div>
								)}

								<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
									<button
										type="button"
										className="v2-icon-btn"
										onClick={() => {
											setAddingFor(addingFor === meta.id ? null : meta.id);
											setForm((prev) => ({
												...prev,
												auth_method: meta.defaultAuth,
												priority: accts.length,
											}));
										}}
									>
										+ Adicionar conta ({accts.length}/20)
									</button>
									{models.length > 0 && (
										<span className="v2-badge">{models.length} modelos</span>
									)}
								</div>

								{addingFor === meta.id && (
									<form
										onSubmit={(e) => void handleAddAccount(e, meta.id)}
										className="v2-form-grid"
										style={{
											borderTop: "1px solid var(--v2-border)",
											paddingTop: 10,
										}}
									>
										<label>
											Rótulo da conta
											<input
												className="v2-input"
												required
												placeholder="Ex.: Trabalho / Pessoal / Ollama Local"
												value={form.label}
												onChange={(e) =>
													setForm({ ...form, label: e.target.value })
												}
											/>
										</label>
										<label>
											Método de autenticação
											<select
												className="v2-select"
												style={{ maxWidth: "100%" }}
												value={form.auth_method}
												onChange={(e) =>
													setForm({ ...form, auth_method: e.target.value })
												}
											>
												<option value="cli">CLI / Perfil local</option>
												<option value="oauth">OAuth</option>
												<option value="device_code">Device Code</option>
												<option value="api_key">Chave API</option>
												<option value="endpoint">
													Endpoint local / OpenAI compat
												</option>
											</select>
										</label>
										{(form.auth_method === "api_key" ||
											meta.id === "openai_compat" ||
											meta.managedCLI) && (
											<label>
												API Key (criptografada com AES-GCM)
												<input
													type="password"
													className="v2-input"
													placeholder="token/chave..."
													value={form.api_key}
													onChange={(e) =>
														setForm({ ...form, api_key: e.target.value })
													}
												/>
											</label>
										)}
										{(meta.id === "openai_compat" ||
											form.auth_method === "endpoint") && (
											<label>
												Endpoint URL
												<input
													className="v2-input"
													placeholder="http://127.0.0.1:11434/v1"
													value={form.endpoint_url}
													onChange={(e) =>
														setForm({ ...form, endpoint_url: e.target.value })
													}
												/>
											</label>
										)}
										{meta.id === "custom_acp" && (
											<>
												<label>
													Comando ACP
													<input
														className="v2-input"
														placeholder="meu-agente"
														value={form.command}
														onChange={(e) =>
															setForm({ ...form, command: e.target.value })
														}
													/>
												</label>
												<label>
													Argumentos (separados por espaço)
													<input
														className="v2-input"
														placeholder="--acp"
														value={form.args}
														onChange={(e) =>
															setForm({ ...form, args: e.target.value })
														}
													/>
												</label>
											</>
										)}
										<div style={{ display: "flex", gap: 8 }}>
											<button
												type="submit"
												className="v2-icon-btn primary"
												disabled={busyKey === `add_${meta.id}`}
											>
												Salvar Conta
											</button>
											<button
												type="button"
												className="v2-icon-btn"
												onClick={() => setAddingFor(null)}
											>
												Cancelar
											</button>
										</div>
									</form>
								)}

								<div
									style={{ display: "flex", flexDirection: "column", gap: 8 }}
								>
									{accts.length === 0 ? (
										<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
											Nenhuma conta configurada ainda.
										</div>
									) : (
										accts.map((acct) => (
											<div
												key={acct.id}
												style={{
													border: "1px solid var(--v2-border)",
													borderRadius: 10,
													padding: 10,
													display: "flex",
													flexDirection: "column",
													gap: 6,
													background: "var(--v2-surface-2)",
												}}
											>
												<div
													style={{
														display: "flex",
														justifyContent: "space-between",
														alignItems: "center",
														gap: 6,
													}}
												>
													<strong style={{ fontSize: 12.5 }}>
														{acct.label}
													</strong>
													<span
														className={`v2-badge ${acct.rate_limit_until ? "warn" : acct.status === "ready" ? "ok" : ""}`}
													>
														{acct.rate_limit_until ? "cooldown" : acct.status}
													</span>
												</div>
												<div style={{ fontSize: 11, color: "var(--v2-muted)" }}>
													{acct.email ? `${acct.email} · ` : ""}
													{acct.plan_type ? `${acct.plan_type} · ` : ""}
													auth: {acct.auth_method}
													{acct.has_api_key ? " · chave salva" : ""}
												</div>
												<div
													style={{ display: "flex", flexWrap: "wrap", gap: 6 }}
												>
													{meta.id !== "ciatto_ai" && (
														<button
															type="button"
															className="v2-mini-btn"
															disabled={
																busyKey ===
																`signin_${acct.provider_id}_${acct.id}`
															}
															onClick={() => void handleSignIn(acct)}
														>
															Entrar
														</button>
													)}
													<button
														type="button"
														className="v2-mini-btn"
														disabled={
															busyKey === `test_${acct.provider_id}_${acct.id}`
														}
														onClick={() => void handleTest(acct)}
													>
														Testar
													</button>
													{acct.id !== "default" && (
														<button
															type="button"
															className="v2-mini-btn"
															disabled={
																busyKey === `del_${acct.provider_id}_${acct.id}`
															}
															onClick={() => void handleDelete(acct)}
														>
															Remover
														</button>
													)}
												</div>
											</div>
										))
									)}
								</div>
							</section>
						);
					})}
				</div>
			</div>
		</div>
	);
}
