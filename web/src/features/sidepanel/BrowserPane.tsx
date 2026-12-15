import { useEffect, useState } from "react";
import {
	activateBrowserTab,
	addBrowserRecordingStep,
	autofillBrowserVault,
	browserAction,
	closeBrowser,
	convertBrowserRecordingToWorkflow,
	createBrowserHandoff,
	deleteVaultCredential,
	fetchBrowserScreenshot,
	fetchBrowserStatus,
	handleBrowserDialog,
	listBrowserHandoffs,
	listBrowserProfiles,
	listBrowserTabs,
	listVaultCredentials,
	navigateBrowser,
	newBrowserTab,
	openBrowser,
	resolveBrowserHandoff,
	saveBrowserProfile,
	saveVaultCredential,
	startBrowserRecording,
	suspendIdleBrowserTabs,
} from "../../api";
import type {
	BrowserHandoff,
	BrowserProfile,
	BrowserScreenshot,
	BrowserStatus,
	BrowserTabInfo,
	VaultCredential,
} from "../../types";

export function BrowserPane({
	botId,
	initialStatus = null,
	initialScreenshot = null,
	initialCredentials,
}: {
	botId?: string;
	initialStatus?: BrowserStatus | null;
	initialScreenshot?: BrowserScreenshot | null;
	initialCredentials?: VaultCredential[];
}) {
	const effectiveBotId = botId || "ciatto";
	const [status, setStatus] = useState<BrowserStatus | null>(initialStatus);
	const [shot, setShot] = useState<BrowserScreenshot | null>(initialScreenshot);
	const [urlInput, setUrlInput] = useState(
		initialStatus?.url || "https://example.com",
	);
	const [headed, setHeaded] = useState(Boolean(initialStatus?.headed));
	const [liveRefresh, setLiveRefresh] = useState(false);
	const [typeText, setTypeText] = useState("");
	const [evalExpr, setEvalExpr] = useState("");
	const [evalOut, setEvalOut] = useState("");
	const [vault, setVault] = useState<VaultCredential[]>(
		initialCredentials ?? [],
	);
	const [showVaultForm, setShowVaultForm] = useState(false);
	const [credForm, setCredForm] = useState({
		label: "",
		domain: "",
		username: "",
		secret: "",
	});
	const [profiles, setProfiles] = useState<BrowserProfile[]>([]);
	const [selectedProfileId, setSelectedProfileId] = useState("");
	const [showProfileForm, setShowProfileForm] = useState(false);
	const [profileForm, setProfileForm] = useState({
		name: "",
		proxy_url: "",
		exit_runner_id: "",
	});
	const [tabs, setTabs] = useState<BrowserTabInfo[]>([]);
	const [recordingId, setRecordingId] = useState("");
	const [handoffs, setHandoffs] = useState<BrowserHandoff[]>([]);
	const [busy, setBusy] = useState(false);
	const [message, setMessage] = useState("");
	const [error, setError] = useState("");

	const loadAll = async () => {
		try {
			const [st, vRes, pRes, tRes, hRes] = await Promise.all([
				fetchBrowserStatus(effectiveBotId),
				listVaultCredentials(effectiveBotId).catch(() => ({ credentials: [] })),
				listBrowserProfiles().catch(() => ({ profiles: [] })),
				listBrowserTabs(effectiveBotId).catch(() => ({ tabs: [] })),
				listBrowserHandoffs(effectiveBotId).catch(() => ({ handoffs: [] })),
			]);
			setStatus(st);
			if (st.url) setUrlInput(st.url);
			setVault(vRes.credentials || []);
			setProfiles(pRes.profiles || []);
			setTabs(tRes.tabs || []);
			setHandoffs(hRes.handoffs || []);
			if (st.running) {
				const s = await fetchBrowserScreenshot(effectiveBotId).catch(
					() => null,
				);
				if (s) setShot(s);
			}
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao consultar navegador.");
		}
	};

	useEffect(() => {
		if (!initialStatus && !initialCredentials) {
			void loadAll();
		}
	}, [effectiveBotId]);

	useEffect(() => {
		if (!liveRefresh || !status?.running) return;
		const t = window.setInterval(() => {
			void fetchBrowserScreenshot(effectiveBotId)
				.then(setShot)
				.catch(() => {});
		}, 2500);
		return () => window.clearInterval(t);
	}, [liveRefresh, status?.running, effectiveBotId]);

	const refreshShot = async () => {
		const s = await fetchBrowserScreenshot(effectiveBotId);
		setShot(s);
		if (s.url) setUrlInput(s.url);
		const tRes = await listBrowserTabs(effectiveBotId).catch(() => ({
			tabs: [],
		}));
		setTabs(tRes.tabs || []);
	};

	const handleOpenOrNav = async (e: React.FormEvent) => {
		e.preventDefault();
		setBusy(true);
		setError("");
		setMessage("");
		try {
			const target = urlInput.trim();
			const st =
				status?.running && status.headed === headed && target
					? await navigateBrowser(effectiveBotId, target)
					: await openBrowser(effectiveBotId, target, headed);
			setStatus(st);
			if (recordingId && target) {
				await addBrowserRecordingStep(effectiveBotId, recordingId, {
					action: "navigate",
					url: target,
				}).catch(() => {});
			}
			await refreshShot();
		} catch (err) {
			setError(err instanceof Error ? err.message : "Falha ao abrir URL.");
		} finally {
			setBusy(false);
		}
	};

	const runBrowserAction = async (
		payload: Parameters<typeof browserAction>[1],
	) => {
		setBusy(true);
		setError("");
		try {
			const res = await browserAction(effectiveBotId, payload);
			if (recordingId) {
				await addBrowserRecordingStep(effectiveBotId, recordingId, {
					action: payload.action,
					x: payload.x,
					y: payload.y,
					text: payload.text,
				}).catch(() => {});
			}
			if (payload.action === "eval" || payload.action === "snapshot") {
				setEvalOut(JSON.stringify(res, null, 2));
			}
			await refreshShot().catch(() => {});
		} catch (err) {
			setError(
				err instanceof Error ? err.message : "Erro na ação do navegador.",
			);
		} finally {
			setBusy(false);
		}
	};

	const handleSaveCred = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!credForm.label.trim() || !credForm.secret) return;
		setBusy(true);
		setError("");
		try {
			await saveVaultCredential({
				bot_id: effectiveBotId,
				label: credForm.label.trim(),
				domain: credForm.domain.trim(),
				username: credForm.username.trim(),
				secret: credForm.secret,
			});
			setCredForm({ label: "", domain: "", username: "", secret: "" });
			setShowVaultForm(false);
			const vRes = await listVaultCredentials(effectiveBotId);
			setVault(vRes.credentials || []);
			setMessage("Credencial criptografada salva no cofre.");
		} catch (err) {
			setError(
				err instanceof Error ? err.message : "Erro ao salvar credencial.",
			);
		} finally {
			setBusy(false);
		}
	};

	const waitingHandoffs = handoffs.filter((h) => h.status === "waiting");

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
			<div
				style={{
					display: "flex",
					alignItems: "center",
					justifyContent: "space-between",
				}}
			>
				<strong style={{ fontSize: 13 }}>
					🌐 Navegador CDP · Perfis, Abas & Live View
				</strong>
				<span
					className={`v2-badge ${status?.running ? "ok" : status?.available ? "warn" : ""}`}
				>
					{status?.running
						? status.headed
							? "Visível"
							: "Headless"
						: status?.available
							? "Pronto"
							: "Chrome off"}
				</span>
			</div>

			{error && <div className="v2-toast err">{error}</div>}
			{message && <div className="v2-toast">{message}</div>}

			{waitingHandoffs.map((h) => (
				<div
					key={h.id}
					className="v2-card"
					style={{ padding: 8, borderColor: "#f59e0b", gap: 6 }}
				>
					<div style={{ fontSize: 12 }}>
						<strong>✋ Intervenção Humana ({h.reason})</strong>:{" "}
						{h.message || "Resolva login/CAPTCHA e retome o agente."}
					</div>
					<div style={{ display: "flex", gap: 6 }}>
						<button
							type="button"
							className="v2-mini-btn v2-btn-primary"
							onClick={async () => {
								await resolveBrowserHandoff(effectiveBotId, h.id, "resolved");
								setHandoffs((prev) =>
									prev.map((x) =>
										x.id === h.id ? { ...x, status: "resolved" } : x,
									),
								);
								setMessage(
									"Handoff resolvido; agente liberado para continuar.",
								);
							}}
						>
							✓ Concluí · Retomar Agente
						</button>
					</div>
				</div>
			))}

			{/* Shared Profiles & Proxies */}
			<div className="v2-card" style={{ padding: 8, gap: 6 }}>
				<div style={{ display: "flex", gap: 6, alignItems: "center" }}>
					<select
						className="v2-select"
						value={selectedProfileId}
						onChange={(e) => setSelectedProfileId(e.target.value)}
					>
						<option value="">Perfil padrão do bot</option>
						{profiles.map((p) => (
							<option key={p.id} value={p.id}>
								{p.name} {p.proxy_url ? "(Proxy)" : ""}{" "}
								{p.exit_runner_id ? `(Runner ${p.exit_runner_id})` : ""}
							</option>
						))}
					</select>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={() => setShowProfileForm((v) => !v)}
					>
						+ Perfil/Proxy
					</button>
				</div>

				{showProfileForm && (
					<div className="v2-form-grid">
						<input
							className="v2-input"
							placeholder="Nome do perfil compartilhado"
							value={profileForm.name}
							onChange={(e) =>
								setProfileForm({ ...profileForm, name: e.target.value })
							}
						/>
						<input
							className="v2-input"
							placeholder="Proxy URL (http/socks5://...)"
							value={profileForm.proxy_url}
							onChange={(e) =>
								setProfileForm({ ...profileForm, proxy_url: e.target.value })
							}
						/>
						<input
							className="v2-input"
							placeholder="Exit Runner ID (opcional)"
							value={profileForm.exit_runner_id}
							onChange={(e) =>
								setProfileForm({
									...profileForm,
									exit_runner_id: e.target.value,
								})
							}
						/>
						<button
							type="button"
							className="v2-mini-btn v2-btn-primary"
							onClick={async () => {
								if (!profileForm.name.trim()) return;
								const saved = await saveBrowserProfile(profileForm);
								setProfiles((prev) => [saved, ...prev]);
								setSelectedProfileId(saved.id);
								setShowProfileForm(false);
								setMessage("Perfil compartilhado criado.");
							}}
						>
							Salvar Perfil
						</button>
					</div>
				)}
			</div>

			<form
				onSubmit={handleOpenOrNav}
				style={{ display: "flex", flexDirection: "column", gap: 6 }}
			>
				<div style={{ display: "flex", gap: 6 }}>
					<input
						className="v2-input"
						placeholder="https://..."
						value={urlInput}
						onChange={(e) => setUrlInput(e.target.value)}
					/>
					<button type="submit" className="v2-icon-btn primary" disabled={busy}>
						{status?.running ? "Ir" : "Abrir"}
					</button>
				</div>

				<div
					style={{
						display: "flex",
						flexWrap: "wrap",
						gap: 6,
						alignItems: "center",
					}}
				>
					<label
						style={{
							display: "inline-flex",
							alignItems: "center",
							gap: 4,
							fontSize: 11.5,
							color: "var(--v2-text-soft)",
						}}
					>
						<input
							type="checkbox"
							checked={headed}
							onChange={(e) => setHeaded(e.target.checked)}
						/>
						Visível
					</label>
					<label
						style={{
							display: "inline-flex",
							alignItems: "center",
							gap: 4,
							fontSize: 11.5,
							color: "var(--v2-text-soft)",
						}}
					>
						<input
							type="checkbox"
							checked={liveRefresh}
							onChange={(e) => setLiveRefresh(e.target.checked)}
						/>
						Auto-refresh
					</label>
					{status?.running && (
						<>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => void runBrowserAction({ action: "back" })}
							>
								←
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => void runBrowserAction({ action: "reload" })}
							>
								↻
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => void refreshShot()}
							>
								📷
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => void runBrowserAction({ action: "snapshot" })}
							>
								DOM
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={async () => {
									await handleBrowserDialog(effectiveBotId, true);
									setMessage("Diálogo aceito.");
								}}
							>
								✓ Alert
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={async () => {
									const ho = await createBrowserHandoff(
										effectiveBotId,
										"login",
										"Login manual solicitado pela UI",
										urlInput,
									);
									setHandoffs((prev) => [
										{
											id: ho.id,
											bot_id: effectiveBotId,
											reason: "login",
											url: urlInput,
											message: "Login manual",
											status: "waiting",
											created_at: new Date().toISOString(),
										},
										...prev,
									]);
								}}
							>
								✋ Pedir Handoff
							</button>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={async () => {
									await closeBrowser(effectiveBotId);
									setStatus((prev) =>
										prev ? { ...prev, running: false } : null,
									);
									setShot(null);
								}}
							>
								Fechar
							</button>
						</>
					)}
				</div>
			</form>

			{/* Multi-Tabs & Idle Suspend */}
			<div className="v2-card" style={{ padding: 8, gap: 6 }}>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						fontSize: 12,
					}}
				>
					<strong>Abas ({tabs.length})</strong>
					<div style={{ display: "flex", gap: 4 }}>
						<button
							type="button"
							className="v2-mini-btn"
							onClick={async () => {
								const r = await newBrowserTab(
									effectiveBotId,
									"https://example.com",
								);
								setTabs((prev) => [...prev, r.tab]);
							}}
						>
							+ Aba
						</button>
						<button
							type="button"
							className="v2-mini-btn"
							onClick={async () => {
								const r = await suspendIdleBrowserTabs(effectiveBotId);
								setMessage(`${r.suspended_count} aba(s) ociosas suspensas.`);
								await refreshShot();
							}}
						>
							Suspender Ociosas
						</button>
					</div>
				</div>
				{tabs.map((t) => (
					<div
						key={t.target_id}
						style={{
							display: "flex",
							justifyContent: "space-between",
							fontSize: 11,
							gap: 4,
						}}
					>
						<span
							style={{
								overflow: "hidden",
								textOverflow: "ellipsis",
								whiteSpace: "nowrap",
							}}
						>
							{t.suspended ? "💤 " : t.active ? "● " : "○ "}
							{t.title || t.url}
						</span>
						<button
							type="button"
							className="v2-mini-btn"
							onClick={async () => {
								await activateBrowserTab(effectiveBotId, t.target_id);
								await refreshShot();
							}}
						>
							{t.suspended ? "Reabrir" : "Focar"}
						</button>
					</div>
				))}
			</div>

			{/* Action Recorder -> Workflow */}
			<div style={{ display: "flex", gap: 6, flexWrap: "wrap" }}>
				{!recordingId ? (
					<button
						type="button"
						className="v2-mini-btn"
						onClick={async () => {
							const rec = await startBrowserRecording(
								effectiveBotId,
								"Ação Browser",
								urlInput,
								selectedProfileId,
							);
							setRecordingId(rec.id);
							setMessage("Gravando passos do navegador...");
						}}
					>
						⏺ Gravar Ações → Workflow
					</button>
				) : (
					<button
						type="button"
						className="v2-mini-btn v2-btn-primary"
						onClick={async () => {
							const wf = await convertBrowserRecordingToWorkflow(
								effectiveBotId,
								recordingId,
							);
							setRecordingId("");
							setMessage(`Workflow criado (${wf.workflow_id}): ${wf.name}`);
						}}
					>
						⏹ Finalizar & Gerar Workflow
					</button>
				)}
			</div>

			{shot && (
				<div
					style={{
						border: "1px solid var(--v2-border)",
						borderRadius: 10,
						overflow: "hidden",
						background: "#000",
					}}
				>
					<img
						src={`data:${shot.mime_type || "image/jpeg"};base64,${shot.data_base64}`}
						alt={shot.title || "Browser Live View"}
						style={{ width: "100%", display: "block", cursor: "crosshair" }}
						onClick={(e) => {
							const rect = e.currentTarget.getBoundingClientRect();
							const x = Math.round(
								((e.clientX - rect.left) / rect.width) * (shot.width || 1280),
							);
							const y = Math.round(
								((e.clientY - rect.top) / rect.height) * (shot.height || 800),
							);
							void runBrowserAction({ action: "click", x, y });
						}}
					/>
					<div
						style={{
							padding: "4px 8px",
							fontSize: 11,
							color: "#cbd5e1",
							background: "#0f172a",
							display: "flex",
							justifyContent: "space-between",
						}}
					>
						<span
							style={{
								overflow: "hidden",
								textOverflow: "ellipsis",
								whiteSpace: "nowrap",
							}}
						>
							{shot.title || shot.url}
						</span>
						<span>
							{shot.width}×{shot.height}
						</span>
					</div>
				</div>
			)}

			{status?.running && (
				<div style={{ display: "flex", gap: 6 }}>
					<input
						className="v2-input"
						placeholder="Digitar na página…"
						value={typeText}
						onChange={(e) => setTypeText(e.target.value)}
					/>
					<button
						type="button"
						className="v2-icon-btn"
						disabled={!typeText || busy}
						onClick={() => {
							void runBrowserAction({ action: "type", text: typeText });
							setTypeText("");
						}}
					>
						Digitar
					</button>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={() =>
							void runBrowserAction({ action: "key", key: "Enter" })
						}
					>
						⏎
					</button>
				</div>
			)}

			<details className="v2-thinking">
				<summary>Console JS / Inspeção DOM</summary>
				<div style={{ display: "flex", gap: 6, marginTop: 8 }}>
					<input
						className="v2-input"
						placeholder="document.title"
						value={evalExpr}
						onChange={(e) => setEvalExpr(e.target.value)}
					/>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={() =>
							void runBrowserAction({ action: "eval", script: evalExpr })
						}
					>
						Eval
					</button>
				</div>
				{evalOut && <pre>{evalOut}</pre>}
			</details>

			<div className="v2-card" style={{ padding: 10, gap: 8 }}>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
					}}
				>
					<strong style={{ fontSize: 12.5 }}>
						🔐 Cofre de Credenciais ({vault.length})
					</strong>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={() => setShowVaultForm((v) => !v)}
					>
						{showVaultForm ? "Fechar" : "+ Nova"}
					</button>
				</div>

				{showVaultForm && (
					<form onSubmit={handleSaveCred} className="v2-form-grid">
						<input
							className="v2-input"
							required
							placeholder="Rótulo (ex.: Portal Admin)"
							value={credForm.label}
							onChange={(e) =>
								setCredForm({ ...credForm, label: e.target.value })
							}
						/>
						<input
							className="v2-input"
							placeholder="Domínio (ex.: app.empresa.com)"
							value={credForm.domain}
							onChange={(e) =>
								setCredForm({ ...credForm, domain: e.target.value })
							}
						/>
						<input
							className="v2-input"
							placeholder="Usuário / E-mail"
							value={credForm.username}
							onChange={(e) =>
								setCredForm({ ...credForm, username: e.target.value })
							}
						/>
						<input
							type="password"
							className="v2-input"
							required
							placeholder="Senha / Token"
							value={credForm.secret}
							onChange={(e) =>
								setCredForm({ ...credForm, secret: e.target.value })
							}
						/>
						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={busy}
						>
							Salvar no Cofre
						</button>
					</form>
				)}

				{vault.length === 0 ? (
					<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
						Armazene logins criptografados (AES-GCM) para preenchimento
						automático sem expor senhas ao histórico.
					</div>
				) : (
					vault.map((cred) => (
						<div
							key={cred.id}
							style={{
								display: "flex",
								justifyContent: "space-between",
								alignItems: "center",
								gap: 6,
								fontSize: 12,
							}}
						>
							<div style={{ minWidth: 0 }}>
								<strong>{cred.label}</strong>
								<div style={{ fontSize: 11, color: "var(--v2-muted)" }}>
									{cred.username}
									{cred.domain ? ` · ${cred.domain}` : ""}
								</div>
							</div>
							<div style={{ display: "flex", gap: 4 }}>
								<button
									type="button"
									className="v2-mini-btn"
									disabled={busy}
									onClick={async () => {
										setBusy(true);
										setError("");
										try {
											const res = await autofillBrowserVault(
												effectiveBotId,
												cred.id,
											);
											setMessage(
												`Preenchido(s) ${res.filled_fields} campo(s) de login.`,
											);
											await refreshShot().catch(() => {});
										} catch (err) {
											setError(
												err instanceof Error
													? err.message
													: "Falha no autofill.",
											);
										} finally {
											setBusy(false);
										}
									}}
								>
									Preencher
								</button>
								<button
									type="button"
									className="v2-mini-btn"
									onClick={async () => {
										await deleteVaultCredential(cred.id);
										setVault((prev) => prev.filter((x) => x.id !== cred.id));
									}}
								>
									×
								</button>
							</div>
						</div>
					))
				)}
			</div>
		</div>
	);
}
