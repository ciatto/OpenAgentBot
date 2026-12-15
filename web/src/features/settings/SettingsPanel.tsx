import { PlugavelPanel } from "../integrations/PlugavelPanel";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useEffect, useState } from "react";
import {
	cleanupStorage,
	createAPIToken,
	deleteLocalTheme,
	getStorageSummary,
	listAPITokens,
	listLocalThemes,
	revokeAPIToken,
	saveLocalTheme,
	saveWorkspaceSettings,
} from "../../api";
import type {
	APITokenItem,
	LocalThemeFile,
	ProviderCatalog,
	Plugin,
	StorageSummary,
	WorkspaceSettings,
} from "../../types";
import { WorkspaceMembers } from "../../WorkspaceMembers";
import {
	applyDocumentLocale,
	isRTLLocale,
	SUPPORTED_LOCALES,
} from "../i18n/i18n";
import { applyTheme, parseCustomTheme, THEME_PRESETS } from "../themes/theme";

export function SettingsPanel({
	settings,
	providers,
	plugins,
	onRefreshIntegrations,
	onSaved,
}: {
	settings: WorkspaceSettings;
	providers: ProviderCatalog;
	plugins?: Plugin[];
	onRefreshIntegrations?: () => Promise<void>;
	onSaved: (next: WorkspaceSettings) => void;
}) {
	const [form, setForm] = useState<WorkspaceSettings>(settings);
	const sections = [
		{
			id: "general",
			label: "Preferências",
			icon: "settings",
			description: "Idioma, aparência, modelos e execução",
		},
		...(plugins
			? ([
					{
						id: "integrations",
						label: "Integrações",
						icon: "flow",
						description: "Conexões e catálogo Plugável",
					},
				] as const)
			: []),
		{
			id: "storage",
			label: "Armazenamento",
			icon: "file",
			description: "Temas, espaço e diagnóstico",
		},
		{
			id: "api",
			label: "API e calendário",
			icon: "key",
			description: "Tokens e acesso programático",
		},
		{
			id: "members",
			label: "Membros",
			icon: "users",
			description: "Acessos ao workspace",
		},
	] as const;
	const [section, setSection] = useState("general");
	const [saving, setSaving] = useState(false);
	const [notice, setNotice] = useState("");
	const [error, setError] = useState("");
	const [tokens, setTokens] = useState<APITokenItem[]>([]);
	const [tokenName, setTokenName] = useState("");
	const [createdSecret, setCreatedSecret] = useState("");
	const [storage, setStorage] = useState<StorageSummary | null>(null);
	const [localThemes, setLocalThemes] = useState<LocalThemeFile[]>([]);
	const [themeDir, setThemeDir] = useState("");
	const [newThemeName, setNewThemeName] = useState("");

	useEffect(() => {
		void listAPITokens()
			.then((r) => setTokens(r.tokens || []))
			.catch(() => {});
		void getStorageSummary()
			.then((s) => setStorage(s))
			.catch(() => {});
		void listLocalThemes()
			.then((r) => {
				setLocalThemes(r.themes || []);
				setThemeDir(r.theme_dir || "");
			})
			.catch(() => {});
	}, []);

	const handleSave = async (e: React.FormEvent) => {
		e.preventDefault();
		setError("");
		setNotice("");
		const parsed = parseCustomTheme(form.custom_theme_json);
		if (!parsed.valid) {
			setError(parsed.error || "Tema JSON inválido.");
			return;
		}
		setSaving(true);
		try {
			const saved = await saveWorkspaceSettings(form);
			applyTheme(saved.theme, saved.custom_theme_json);
			applyDocumentLocale(saved.locale);
			onSaved(saved);
			setNotice("Configurações salvas e idioma/tema aplicados.");
		} catch (err) {
			setError(
				err instanceof Error ? err.message : "Erro ao salvar configurações.",
			);
		} finally {
			setSaving(false);
		}
	};

	const handleDownloadDiagnostics = async () => {
		setError("");
		try {
			const resp = await fetch("/api/system/diagnostics/export", {
				method: "POST",
				credentials: "same-origin",
			});
			if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
			const blob = await resp.blob();
			const url = URL.createObjectURL(blob);
			const a = document.createElement("a");
			a.href = url;
			a.download = "ciatto-diagnostics.zip";
			document.body.appendChild(a);
			a.click();
			a.remove();
			URL.revokeObjectURL(url);
			setNotice("Pacote de diagnóstico exportado (.zip).");
		} catch (err) {
			setError(
				err instanceof Error ? err.message : "Erro ao exportar diagnóstico.",
			);
		}
	};

	return (
		<div className="v2-page v2-settings-page">
			<div className="v2-page-inner v2-settings-layout">
				<div>
					<h2 style={{ margin: 0 }}>Configurações</h2>
					<p
						style={{
							margin: "4px 0 0",
							color: "var(--v2-muted)",
							fontSize: 13,
						}}
					>
						Gerencie execução, idioma, aparência, armazenamento e acesso ao
						workspace.
					</p>
				</div>

				{error && <div className="v2-toast err">{error}</div>}
				{notice && <div className="v2-toast">{notice}</div>}
				<div className="v2-settings-body">
					<nav
						className="v2-settings-nav"
						aria-label="Categorias de configurações"
					>
						{sections.map((item) => (
							<button
								key={item.id}
								type="button"
								aria-pressed={section === item.id}
								onClick={() => {
									setSection(item.id);
									setCreatedSecret("");
								}}
							>
								<WorkspaceIcon name={item.icon} size={18} />
								<span>
									<strong>{item.label}</strong>
									<small>{item.description}</small>
								</span>
							</button>
						))}
					</nav>
					<div className="v2-settings-content">
						{plugins && (
							<div hidden={section !== "integrations"}>
								<PlugavelPanel
									plugins={plugins}
									onRefresh={onRefreshIntegrations}
								/>
							</div>
						)}
						<div hidden={section !== "general"}>
							<form onSubmit={handleSave} className="v2-card v2-form-grid">
								<h3 className="v2-section-icon">
									<WorkspaceIcon name="settings" /> Preferências
								</h3>

								<label>
									<span>
										Idioma{" "}
										{isRTLLocale(form.locale) && (
											<span className="v2-badge ok">RTL ativo</span>
										)}
									</span>
									<select
										className="v2-select"
										style={{ maxWidth: "100%" }}
										value={form.locale || "pt-BR"}
										onChange={(e) => {
											const locale = e.target.value;
											setForm({ ...form, locale });
											applyDocumentLocale(locale);
										}}
									>
										{SUPPORTED_LOCALES.map((loc) => (
											<option key={loc.code} value={loc.code}>
												{loc.label} {loc.rtl ? "(RTL)" : ""}
											</option>
										))}
									</select>
								</label>

								<label>
									Autonomia padrão dos bots
									<select
										className="v2-select"
										style={{ maxWidth: "100%" }}
										value={form.autonomy_default}
										onChange={(e) =>
											setForm({ ...form, autonomy_default: e.target.value })
										}
									>
										<option value="autonomous">
											Autônomo (respeita os acessos concedidos)
										</option>
										<option value="supervised">Supervisionado</option>
										<option value="enterprise">
											Enterprise (aprovações em ações externas)
										</option>
									</select>
								</label>

								<label>
									Revisão da memória (turnos)
									<input
										type="number"
										min={0}
										max={200}
										className="v2-input"
										value={form.memory_review_interval}
										onChange={(e) =>
											setForm({
												...form,
												memory_review_interval: Number(e.target.value) || 0,
											})
										}
									/>
									<small className="v2-settings-help">
										Preferência salva; a revisão automática ainda não foi
										certificada.
									</small>
								</label>

								<div style={{ display: "flex", gap: 8 }}>
									<label style={{ flex: 1 }}>
										Cota de referência (MB)
										<input
											type="number"
											min={128}
											max={102400}
											className="v2-input"
											value={form.storage_quota_mb ?? 2048}
											onChange={(e) =>
												setForm({
													...form,
													storage_quota_mb: Number(e.target.value) || 2048,
												})
											}
										/>
										<small className="v2-settings-help">
											A cota orienta o relatório; não bloqueia gravações.
										</small>
									</label>
									<label style={{ flex: 1 }}>
										Retenção (dias)
										<input
											type="number"
											min={1}
											max={3650}
											className="v2-input"
											value={form.retention_days ?? 90}
											onChange={(e) =>
												setForm({
													...form,
													retention_days: Number(e.target.value) || 90,
												})
											}
										/>
									</label>
								</div>

								<label>
									Provedor padrão para novos bots
									<select
										className="v2-select"
										style={{ maxWidth: "100%" }}
										value={form.default_provider_id}
										onChange={(e) =>
											setForm({ ...form, default_provider_id: e.target.value })
										}
									>
										<option value="">Detecção automática</option>
										<option value="codex">OpenAI Codex</option>
										<option value="claude">Anthropic Claude Code</option>
										<option value="antigravity">
											Gemini (Antigravity CLI)
										</option>
										<option value="ciatto_ai">Ciatto AI Gateway</option>
										<option value="openai_compat">OpenAI Compatível</option>
									</select>
								</label>

								{form.default_provider_id &&
									(providers.models[form.default_provider_id] || []).length >
										0 && (
										<label>
											Modelo padrão
											<select
												className="v2-select"
												style={{ maxWidth: "100%" }}
												value={form.default_model_id}
												onChange={(e) =>
													setForm({ ...form, default_model_id: e.target.value })
												}
											>
												<option value="">Primeiro disponível</option>
												{(providers.models[form.default_provider_id] || []).map(
													(m) => (
														<option key={m.id} value={m.id}>
															{m.name || m.id}
														</option>
													),
												)}
											</select>
										</label>
									)}

								<label>
									Tema
									<select
										className="v2-select"
										style={{ maxWidth: "100%" }}
										value={form.theme}
										onChange={(e) => {
											const theme = e.target.value;
											setForm({ ...form, theme });
											applyTheme(theme, form.custom_theme_json);
										}}
									>
										<option value="system">Sistema (Automático)</option>
										<option value="dark">Escuro</option>
										<option value="light">Claro</option>
										<option value="custom">Customizado (JSON)</option>
									</select>
								</label>

								<div>
									<div
										style={{
											fontSize: 12,
											color: "var(--v2-text-soft)",
											marginBottom: 6,
										}}
									>
										Paletas prontas
									</div>
									<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
										{THEME_PRESETS.map((p) => (
											<button
												key={p.id}
												type="button"
												className="v2-mini-btn"
												onClick={() => {
													const jsonStr = JSON.stringify(
														{ base: p.base, ...p.vars },
														null,
														2,
													);
													setForm((prev) => ({
														...prev,
														theme: "custom",
														custom_theme_json: jsonStr,
													}));
													applyTheme("custom", jsonStr);
												}}
											>
												{p.label}
											</button>
										))}
									</div>
								</div>

								<details
									className="v2-settings-advanced"
									open={form.theme === "custom"}
								>
									<summary>Tema avançado (JSON)</summary>
									<label>
										Tema Customizado (JSON de variáveis CSS)
										<textarea
											className="v2-textarea"
											rows={4}
											style={{
												fontFamily: "ui-monospace, Menlo, monospace",
												fontSize: 12,
											}}
											placeholder={
												'{\n  "base": "dark",\n  "--v2-accent": "#f5f5f5"\n}'
											}
											value={form.custom_theme_json || ""}
											onChange={(e) =>
												setForm({ ...form, custom_theme_json: e.target.value })
											}
										/>
									</label>
								</details>

								<button
									type="submit"
									className="v2-icon-btn primary"
									disabled={saving}
								>
									{saving ? "Salvando…" : "Salvar Configurações"}
								</button>
							</form>
						</div>

						<div hidden={section !== "storage"}>
							<div className="v2-card" style={{ gap: 10 }}>
								<h3>Temas locais e armazenamento</h3>
								{themeDir && (
									<details className="v2-settings-advanced">
										<summary>Diretório local</summary>
										<code className="v2-settings-path">{themeDir}</code>
									</details>
								)}
								<div style={{ display: "flex", gap: 6 }}>
									<input
										className="v2-input"
										placeholder="Nome do tema local (ex.: black)"
										value={newThemeName}
										onChange={(e) => setNewThemeName(e.target.value)}
									/>
									<button
										type="button"
										className="v2-icon-btn"
										onClick={async () => {
											const parsed = parseCustomTheme(form.custom_theme_json);
											const vars: Record<string, string> =
												parsed.valid && Object.keys(parsed.vars).length > 0
													? { base: parsed.base || "dark", ...parsed.vars }
													: { base: "dark", "--v2-accent": "#f5f5f5" };
											if (!newThemeName.trim()) return;
											await saveLocalTheme(newThemeName.trim(), vars);
											setNewThemeName("");
											const res = await listLocalThemes().catch(() => ({
												themes: [],
												theme_dir: themeDir,
											}));
											setLocalThemes(res.themes || []);
											setNotice("Tema salvo no diretório local.");
										}}
									>
										Salvar Tema Local
									</button>
								</div>
								{localThemes.length > 0 && (
									<div
										style={{ display: "flex", flexDirection: "column", gap: 4 }}
									>
										{localThemes.map((lt) => (
											<div
												key={lt.name}
												style={{
													display: "flex",
													justifyContent: "space-between",
													alignItems: "center",
													fontSize: 12,
												}}
											>
												<span>{lt.name}</span>
												<div style={{ display: "flex", gap: 4 }}>
													<button
														type="button"
														className="v2-mini-btn"
														onClick={() => {
															const js = JSON.stringify(lt.variables, null, 2);
															setForm((prev) => ({
																...prev,
																theme: "custom",
																custom_theme_json: js,
															}));
															applyTheme("custom", js);
														}}
													>
														Aplicar
													</button>
													<button
														type="button"
														className="v2-mini-btn danger"
														onClick={async () => {
															await deleteLocalTheme(lt.name);
															setLocalThemes((prev) =>
																prev.filter((x) => x.name !== lt.name),
															);
														}}
													>
														Excluir
													</button>
												</div>
											</div>
										))}
									</div>
								)}

								<hr
									style={{
										borderColor: "var(--v2-border)",
										width: "100%",
										margin: "4px 0",
									}}
								/>

								<div style={{ fontSize: 12.5 }}>
									<strong>Uso de Armazenamento:</strong>{" "}
									{storage
										? `${(storage.total_bytes / (1024 * 1024)).toFixed(2)} MB / ${storage.quota_mb} MB (${storage.media_assets} mídias)`
										: "Consultando métricas locais…"}
								</div>
								<div style={{ display: "flex", flexWrap: "wrap", gap: 8 }}>
									<button
										type="button"
										className="v2-icon-btn"
										onClick={async () => {
											const res = await cleanupStorage();
											setStorage(
												await getStorageSummary().catch(() => storage),
											);
											setNotice(
												`Limpeza concluída: ${res.removed_count} itens (${res.freed_bytes} bytes liberados).`,
											);
										}}
									>
										<WorkspaceIcon name="trash" size={16} /> Limpar
										armazenamento
									</button>
									<button
										type="button"
										className="v2-icon-btn primary"
										onClick={() => void handleDownloadDiagnostics()}
									>
										<WorkspaceIcon name="save" size={16} /> Exportar diagnóstico
									</button>
								</div>
							</div>
						</div>
						<div hidden={section !== "api"}>
							<div className="v2-card">
								<h3>API Local para Scripts (/v1) & iCalendar</h3>
								<p
									style={{
										margin: 0,
										fontSize: 12.5,
										color: "var(--v2-muted)",
									}}
								>
									Use tokens <code>cbt_...</code> em scripts bash/Python com{" "}
									<code>Authorization: Bearer cbt_...</code> em{" "}
									<code>/v1/agents</code>, <code>/v1/workflows</code> e{" "}
									<code>/v1/memory</code>.
								</p>
								<div style={{ display: "flex", gap: 6 }}>
									<input
										className="v2-input"
										placeholder="Nome do token (ex.: Script Backup Mac)"
										value={tokenName}
										onChange={(e) => setTokenName(e.target.value)}
									/>
									<button
										type="button"
										className="v2-icon-btn primary"
										onClick={async () => {
											if (!tokenName.trim()) return;
											const created = await createAPIToken(tokenName.trim());
											setCreatedSecret(created.token);
											setTokenName("");
											const res = await listAPITokens();
											setTokens(res.tokens || []);
										}}
									>
										+ Token
									</button>
								</div>
								{createdSecret && (
									<div
										className="v2-toast"
										style={{ overflowWrap: "anywhere" }}
									>
										<strong>Token (exibido uma vez):</strong>{" "}
										<code>{createdSecret}</code>
									</div>
								)}
								<div className="v2-file-list">
									{tokens.map((tok) => (
										<div key={tok.id} className="v2-file-row">
											<span>{tok.name}</span>
											<button
												type="button"
												className="v2-mini-btn"
												onClick={async () => {
													await revokeAPIToken(tok.id);
													setTokens((prev) =>
														prev.filter((x) => x.id !== tok.id),
													);
												}}
											>
												Revogar
											</button>
										</div>
									))}
								</div>
								<a
									href="/api/calendar.ics"
									target="_blank"
									rel="noopener noreferrer"
									className="v2-icon-btn"
									style={{ textDecoration: "none", width: "fit-content" }}
								>
									<WorkspaceIcon name="calendar" size={16} /> Calendário (.ics)
								</a>
							</div>
						</div>
						<div hidden={section !== "members"}>
							<div className="v2-card">
								<h3>Membros & Convites do Workspace</h3>
								<WorkspaceMembers />
							</div>
						</div>
					</div>
				</div>
			</div>
		</div>
	);
}
