import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useEffect, useMemo, useState } from "react";
import {
	checkHostHealth,
	checkSystemUpdate,
	createPairingInvite,
	deleteHost,
	deletePairingInvite,
	deleteRunner,
	fetchRunners,
	getExtensionTabs,
	listHosts,
	listPairingInvites,
	pairRunner,
	saveHost,
} from "../../api";
import type {
	ExtensionStatus,
	HostServer,
	PairingInvite,
	RunnerNode,
	UpdateCheckResult,
} from "../../types";
import { encodeQRMatrix, qrMatrixToSvgPath } from "./qr";

export function RunnersPanel({
	initialRunners,
	initialInvites,
	initialHosts,
	initialExtension,
}: {
	initialRunners?: RunnerNode[];
	initialInvites?: PairingInvite[];
	initialHosts?: HostServer[];
	initialExtension?: ExtensionStatus;
}) {
	const [runners, setRunners] = useState<RunnerNode[]>(initialRunners ?? []);
	const [invites, setInvites] = useState<PairingInvite[]>(initialInvites ?? []);
	const [hosts, setHosts] = useState<HostServer[]>(initialHosts ?? []);
	const [extStatus, setExtStatus] = useState<ExtensionStatus>(
		initialExtension ?? { connected: false, tabs: [] },
	);
	const [name, setName] = useState("");
	const [inviteKind, setInviteKind] = useState<
		"runner" | "mobile" | "extension" | "cross_server"
	>("mobile");
	const [inviteLabel, setInviteLabel] = useState("");
	const [activeQR, setActiveQR] = useState<PairingInvite | null>(
		initialInvites?.[0] ?? null,
	);
	const [hostName, setHostName] = useState("");
	const [hostUrl, setHostUrl] = useState("");
	const [hostToken, setHostToken] = useState("");
	const [updateChannel, setUpdateChannel] = useState<"stable" | "beta">(
		"stable",
	);
	const [updateInfo, setUpdateInfo] = useState<{
		check: UpdateCheckResult;
		platform: string;
		arch: string;
	} | null>(null);
	const [pairingResult, setPairingResult] = useState<{
		id: string;
		name: string;
		token: string;
		command: string;
	} | null>(null);
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");

	const qrMatrix = useMemo(() => {
		if (!activeQR?.qr_payload) return null;
		return encodeQRMatrix(activeQR.qr_payload);
	}, [activeQR?.qr_payload]);

	const loadAll = async () => {
		setBusy(true);
		setError("");
		try {
			const [rRes, iRes, hRes, eRes] = await Promise.all([
				fetchRunners(),
				listPairingInvites().catch(() => ({ invites: [] })),
				listHosts().catch(() => ({ hosts: [] })),
				getExtensionTabs().catch(() => ({ connected: false, tabs: [] })),
			]);
			setRunners(rRes.runners || []);
			setInvites(iRes.invites || []);
			setHosts(hRes.hosts || []);
			setExtStatus(eRes);
			if (!activeQR && iRes.invites?.length) {
				setActiveQR(iRes.invites[0]);
			}
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao listar runners.");
		} finally {
			setBusy(false);
		}
	};

	useEffect(() => {
		if (!initialRunners) void loadAll();
	}, []);

	const handlePair = async (e: React.FormEvent) => {
		e.preventDefault();
		setBusy(true);
		setError("");
		try {
			const res = await pairRunner(name.trim() || "Mac / VPS Runner");
			setPairingResult(res);
			setName("");
			await loadAll();
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao parear runner.");
		} finally {
			setBusy(false);
		}
	};

	const handleCreateQRInvite = async (e: React.FormEvent) => {
		e.preventDefault();
		setBusy(true);
		setError("");
		try {
			const inv = await createPairingInvite({
				kind: inviteKind,
				label: inviteLabel.trim() || `Convite ${inviteKind}`,
				ttl_minutes: 30,
			});
			setActiveQR(inv);
			setInviteLabel("");
			await loadAll();
		} catch (err) {
			setError(
				err instanceof Error ? err.message : "Erro ao gerar convite QR.",
			);
		} finally {
			setBusy(false);
		}
	};

	const handleSaveHost = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!hostName.trim() || !hostUrl.trim()) return;
		setBusy(true);
		setError("");
		try {
			await saveHost({
				name: hostName.trim(),
				base_url: hostUrl.trim(),
				auth_token: hostToken.trim(),
			});
			setHostName("");
			setHostUrl("");
			setHostToken("");
			await loadAll();
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao salvar servidor.");
		} finally {
			setBusy(false);
		}
	};

	const handleRevoke = async (id: string) => {
		setBusy(true);
		try {
			await deleteRunner(id);
			await loadAll();
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao revogar runner.");
		} finally {
			setBusy(false);
		}
	};

	return (
		<div className="v2-page">
			<div className="v2-page-inner">
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						gap: 12,
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>Runners</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							Execute CLIs locais, gere QR Codes de pareamento mobile/extensão,
							gerencie múltiplos servidores e atualizações desktop.
						</p>
					</div>
					<button
						type="button"
						className="v2-icon-btn"
						onClick={() => void loadAll()}
						disabled={busy}
					>
						↻ Atualizar
					</button>
				</div>

				{error && <div className="v2-toast err">{error}</div>}

				<form
					onSubmit={handlePair}
					className="v2-card"
					style={{
						flexDirection: "row",
						flexWrap: "wrap",
						alignItems: "center",
					}}
				>
					<input
						className="v2-input"
						style={{ flex: "1 1 240px" }}
						placeholder="Nome da máquina (ex.: MacBook Elton, VPS Produção)"
						value={name}
						onChange={(e) => setName(e.target.value)}
					/>
					<button type="submit" className="v2-icon-btn primary" disabled={busy}>
						+ Gerar Token de Pareamento
					</button>
				</form>

				{pairingResult && (
					<div className="v2-card" style={{ borderColor: "var(--v2-accent)" }}>
						<div
							style={{
								display: "flex",
								justifyContent: "space-between",
								alignItems: "center",
							}}
						>
							<strong>
								Execute na máquina destino ({pairingResult.name}):
							</strong>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => setPairingResult(null)}
							>
								×
							</button>
						</div>
						<pre
							className="v2-diff"
							style={{ margin: 0, whiteSpace: "pre-wrap" }}
						>
							{pairingResult.command}
						</pre>
						<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
							Este token é exibido uma única vez por segurança.
						</div>
					</div>
				)}

				<div className="v2-grid-cards">
					{runners.length === 0 ? (
						<div
							className="v2-card"
							style={{ color: "var(--v2-muted)", fontSize: 13 }}
						>
							Nenhum runner pareado ainda. No modo Local/Híbrido, o próprio
							servidor já executa CLIs locais diretamente.
						</div>
					) : (
						runners.map((r) => (
							<div key={r.id} className="v2-card">
								<div
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "center",
									}}
								>
									<strong>{r.name}</strong>
									<span
										className={`v2-badge ${r.status === "online" ? "ok" : ""}`}
									>
										{r.status}
									</span>
								</div>
								<div style={{ fontSize: 12, color: "var(--v2-text-soft)" }}>
									{r.os || "?"} / {r.arch || "?"} ·{" "}
									{r.hostname || "sem hostname"}
								</div>
								{r.capabilities?.providers && (
									<div style={{ display: "flex", flexWrap: "wrap", gap: 4 }}>
										{r.capabilities.providers
											.filter((p) => p.installed)
											.map((p) => (
												<span key={p.provider_id} className="v2-badge ok">
													{p.provider_id}
												</span>
											))}
									</div>
								)}
								<div
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "center",
										marginTop: "auto",
									}}
								>
									<small style={{ color: "var(--v2-muted)" }}>
										{r.last_seen_at
											? `Visto: ${new Date(r.last_seen_at).toLocaleString("pt-BR")}`
											: "Aguardando conexão"}
									</small>
									<button
										type="button"
										className="v2-icon-btn danger"
										onClick={() => void handleRevoke(r.id)}
									>
										Revogar
									</button>
								</div>
							</div>
						))
					)}
				</div>

				{/* Pareamento QR Code & Convites */}
				<div className="v2-card">
					<div
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
						}}
					>
						<strong className="v2-section-icon">
							<WorkspaceIcon name="device" size={18} />{" "}
							<span>Parear dispositivo</span>
						</strong>
						<span className="v2-badge">ciatto://pair</span>
					</div>
					<form
						onSubmit={handleCreateQRInvite}
						style={{ display: "flex", flexWrap: "wrap", gap: 8, marginTop: 8 }}
					>
						<select
							className="v2-select"
							value={inviteKind}
							onChange={(e) =>
								setInviteKind(
									e.target.value as
										| "runner"
										| "mobile"
										| "extension"
										| "cross_server",
								)
							}
						>
							<option value="mobile">App iOS / Android</option>
							<option value="runner">Runner Mac / Windows / Linux</option>
							<option value="extension">Extensão Chrome MV3</option>
							<option value="cross_server">
								Servidor Remoto (Cross-Server)
							</option>
						</select>
						<input
							className="v2-input"
							style={{ flex: "1 1 180px" }}
							placeholder="Rótulo do dispositivo"
							value={inviteLabel}
							onChange={(e) => setInviteLabel(e.target.value)}
						/>
						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={busy}
						>
							Gerar QR Code
						</button>
					</form>

					{activeQR && qrMatrix && (
						<div
							style={{
								display: "flex",
								flexWrap: "wrap",
								gap: 14,
								alignItems: "center",
								marginTop: 10,
							}}
						>
							<div
								style={{
									background: "#fff",
									padding: 8,
									borderRadius: 8,
									lineHeight: 0,
								}}
							>
								<svg
									width={132}
									height={132}
									viewBox={`0 0 ${qrMatrix.length} ${qrMatrix.length}`}
									role="img"
									aria-label="QR Code de pareamento Ciatto"
								>
									<rect width="100%" height="100%" fill="#ffffff" />
									<path d={qrMatrixToSvgPath(qrMatrix)} fill="#0f172a" />
								</svg>
							</div>
							<div style={{ flex: "1 1 240px", fontSize: 12 }}>
								<div>
									<strong>{activeQR.label}</strong>{" "}
									<span className="v2-badge ok">{activeQR.kind}</span>
								</div>
								<div style={{ marginTop: 4, color: "var(--v2-muted)" }}>
									Código: <code>{activeQR.code}</code>
								</div>
								<pre
									className="v2-diff"
									style={{
										margin: "6px 0",
										whiteSpace: "break-spaces",
										wordBreak: "break-all",
									}}
								>
									{activeQR.deep_link}
								</pre>
							</div>
						</div>
					)}

					{invites.length > 0 && (
						<div
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 4,
								marginTop: 8,
							}}
						>
							{invites.slice(0, 5).map((inv) => (
								<div
									key={inv.id}
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "center",
										fontSize: 12,
									}}
								>
									<span>
										{inv.label} ({inv.kind}) ·{" "}
										{inv.claimed_at ? `Pareado (${inv.claimed_by})` : inv.code}
									</span>
									<div style={{ display: "flex", gap: 6 }}>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={() => setActiveQR(inv)}
										>
											QR
										</button>
										<button
											type="button"
											className="v2-mini-btn danger"
											onClick={() =>
												void deletePairingInvite(inv.id).then(() => loadAll())
											}
										>
											Revogar
										</button>
									</div>
								</div>
							))}
						</div>
					)}
				</div>

				{/* Multi-Server Host Manager */}
				<div className="v2-card">
					<div
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
						}}
					>
						<strong className="v2-section-icon">
							<WorkspaceIcon name="globe" size={18} /> <span>Servidores</span>
						</strong>
						<span className="v2-badge">{hosts.length} hosts</span>
					</div>
					<form
						onSubmit={handleSaveHost}
						style={{ display: "flex", flexWrap: "wrap", gap: 8, marginTop: 8 }}
					>
						<input
							className="v2-input"
							placeholder="Nome (ex.: Mac Studio)"
							value={hostName}
							onChange={(e) => setHostName(e.target.value)}
						/>
						<input
							className="v2-input"
							placeholder="https://host.exemplo.com"
							value={hostUrl}
							onChange={(e) => setHostUrl(e.target.value)}
						/>
						<input
							className="v2-input"
							type="password"
							placeholder="Token opcional"
							value={hostToken}
							onChange={(e) => setHostToken(e.target.value)}
						/>
						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={busy}
						>
							Adicionar Host
						</button>
					</form>
					{hosts.length > 0 && (
						<div
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 6,
								marginTop: 8,
							}}
						>
							{hosts.map((h) => (
								<div
									key={h.id}
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "center",
										fontSize: 12,
									}}
								>
									<div>
										<strong>{h.name}</strong> ·{" "}
										<span style={{ color: "var(--v2-muted)" }}>
											{h.base_url}
										</span>{" "}
										<span
											className={`v2-badge ${h.status === "online" ? "ok" : ""}`}
										>
											{h.status}
										</span>
									</div>
									<div style={{ display: "flex", gap: 6 }}>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={() =>
												void checkHostHealth(h.id).then(() => loadAll())
											}
										>
											Health Check
										</button>
										<button
											type="button"
											className="v2-mini-btn danger"
											onClick={() =>
												void deleteHost(h.id).then(() => loadAll())
											}
										>
											Remover
										</button>
									</div>
								</div>
							))}
						</div>
					)}
				</div>

				{/* Extensão Chrome & Auto-Updater Desktop */}
				<div className="v2-grid-cards">
					<div className="v2-card">
						<div
							style={{
								display: "flex",
								justifyContent: "space-between",
								alignItems: "center",
							}}
						>
							<strong className="v2-section-icon">
								<WorkspaceIcon name="puzzle" size={18} />{" "}
								<span>Extensão Chrome</span>
							</strong>
							<span className={`v2-badge ${extStatus.connected ? "ok" : ""}`}>
								{extStatus.connected
									? `${extStatus.tabs.length} abas`
									: "Desconectada"}
							</span>
						</div>
						<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
							Controle abas reais do usuário e leia feeds do X/Twitter gerando
							um QR do tipo <code>extension</code>.
						</div>
						{extStatus.tabs.slice(0, 4).map((t) => (
							<div key={t.tab_id} style={{ fontSize: 11.5 }}>
								<WorkspaceIcon name="globe" size={14} /> {t.title || t.url}
							</div>
						))}
					</div>

					<div className="v2-card">
						<div
							style={{
								display: "flex",
								justifyContent: "space-between",
								alignItems: "center",
							}}
						>
							<strong className="v2-section-icon">
								<WorkspaceIcon name="arrowUp" size={18} />{" "}
								<span>Atualizações desktop</span>
							</strong>
							<span className="v2-badge ok">v3.0.0</span>
						</div>
						<div style={{ display: "flex", gap: 8, alignItems: "center" }}>
							<select
								className="v2-select"
								value={updateChannel}
								onChange={(e) =>
									setUpdateChannel(e.target.value as "stable" | "beta")
								}
							>
								<option value="stable">Canal Stable</option>
								<option value="beta">Canal Beta</option>
							</select>
							<button
								type="button"
								className="v2-icon-btn"
								onClick={async () => {
									const res = await checkSystemUpdate(updateChannel).catch(
										() => null,
									);
									if (res) setUpdateInfo(res);
								}}
							>
								Verificar Atualizações
							</button>
						</div>
						{updateInfo && (
							<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
								Versão {updateInfo.check.current_version} ({updateInfo.platform}
								/{updateInfo.arch}) ·{" "}
								{updateInfo.check.update_available
									? `Nova versão ${updateInfo.check.latest_version}`
									: "Atualizado"}
							</div>
						)}
					</div>
				</div>
			</div>
		</div>
	);
}
