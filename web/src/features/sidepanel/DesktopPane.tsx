import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useEffect, useState } from "react";
import {
	fetchComputerPermissions,
	fetchComputerScreenshot,
	fetchComputerStatus,
	listComputerWindows,
	performComputerAction,
	postWebRTCSignal,
	saveComputerPermissions,
} from "../../api";
import type {
	ComputerPermissions,
	ComputerScreenshot,
	ComputerStatus,
	ComputerWindowInfo,
} from "../../types";

export function DesktopPane({
	runnerId = "",
	initialStatus = null,
	initialScreenshot = null,
}: {
	runnerId?: string;
	initialStatus?: ComputerStatus | null;
	initialScreenshot?: ComputerScreenshot | null;
}) {
	const [status, setStatus] = useState<ComputerStatus | null>(initialStatus);
	const [shot, setShot] = useState<ComputerScreenshot | null>(
		initialScreenshot,
	);
	const [windows, setWindows] = useState<ComputerWindowInfo[]>([]);
	const [policy, setPolicy] = useState<ComputerPermissions>({
		allow_screenshot: true,
		allow_click: true,
		allow_type: true,
		allow_key: true,
		allow_open_app: true,
	});
	const [typeText, setTypeText] = useState("");
	const [appName, setAppName] = useState("");
	const [liveStream, setLiveStream] = useState(false);
	const [webrtcStatus, setWebrtcStatus] = useState("");
	const [busy, setBusy] = useState(false);
	const [message, setMessage] = useState("");
	const [error, setError] = useState("");

	const loadStatus = async () => {
		try {
			const [st, pol] = await Promise.all([
				fetchComputerStatus(runnerId),
				fetchComputerPermissions().catch(() => ({ policy })),
			]);
			setStatus(st);
			if (pol.policy) setPolicy(pol.policy);
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Erro ao consultar Computer Use.",
			);
		}
	};

	useEffect(() => {
		if (!initialStatus) void loadStatus();
	}, [runnerId]);

	const capture = async () => {
		setBusy(true);
		setError("");
		try {
			setShot(await fetchComputerScreenshot(runnerId));
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha ao capturar tela.");
		} finally {
			setBusy(false);
		}
	};

	const togglePerm = async (
		key:
			| "allow_screenshot"
			| "allow_click"
			| "allow_type"
			| "allow_key"
			| "allow_open_app",
	) => {
		const next = { ...policy, [key]: !policy[key] };
		setPolicy(next);
		await saveComputerPermissions(next).catch(() => {});
	};

	const runAction = async (
		payload: Parameters<typeof performComputerAction>[0],
		successMsg: string,
	) => {
		setBusy(true);
		setError("");
		setMessage("");
		try {
			const res = await performComputerAction({
				...payload,
				runner_id: runnerId,
			});
			setMessage(res.output ? `${successMsg}: ${res.output}` : successMsg);
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha na ação desktop.");
		} finally {
			setBusy(false);
		}
	};

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
			<div className="v2-desktop-toolbar">
				<strong style={{ fontSize: 13 }}>
					Computador · {status?.platform || "host"}
				</strong>
				<div className="v2-desktop-toolbar-actions">
					<button
						type="button"
						className={`v2-mini-btn ${liveStream ? "primary" : ""}`}
						onClick={() => setLiveStream((v) => !v)}
					>
						<WorkspaceIcon name={liveStream ? "close" : "play"} size={16} />{" "}
						{liveStream ? "Parar" : "Ao vivo"}
					</button>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={async () => {
							const res = await postWebRTCSignal(
								`desk_${runnerId || "host"}`,
								"viewer",
								"offer_request",
							).catch(() => null);
							if (res) setWebrtcStatus(`WebRTC sinal #${res.seq}`);
						}}
					>
						WebRTC P2P
					</button>
					<button
						type="button"
						className="v2-icon-btn"
						onClick={() => void capture()}
						disabled={busy}
					>
						Capturar tela
					</button>
				</div>
			</div>

			{webrtcStatus && <div className="v2-badge ok">{webrtcStatus}</div>}

			{liveStream && (
				<div
					style={{
						border: "1px solid var(--v2-accent)",
						borderRadius: 10,
						overflow: "hidden",
						background: "#000",
					}}
				>
					<img
						src={`/api/computer/stream?fps=4${runnerId ? `&runner_id=${encodeURIComponent(runnerId)}` : ""}`}
						alt="Stream ao vivo do desktop"
						style={{ width: "100%", display: "block", cursor: "crosshair" }}
						onClick={(e) => {
							const rect = e.currentTarget.getBoundingClientRect();
							const nx = e.currentTarget.naturalWidth || 1280;
							const ny = e.currentTarget.naturalHeight || 800;
							const x = Math.round(((e.clientX - rect.left) / rect.width) * nx);
							const y = Math.round(((e.clientY - rect.top) / rect.height) * ny);
							void runAction({ action: "click", x, y }, `Clique (${x},${y})`);
						}}
					/>
				</div>
			)}

			{status && (
				<div className="v2-card" style={{ padding: 10, gap: 6 }}>
					<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
						<span className={`v2-badge ${status.supported ? "ok" : "warn"}`}>
							{status.supported ? "Suportado" : "Limitado"}
						</span>
						<span
							className={`v2-badge ${status.screenshot_available ? "ok" : ""}`}
						>
							Captura: {status.screenshot_available ? "OK" : "Off"}
						</span>
						<span className={`v2-badge ${status.input_available ? "ok" : ""}`}>
							Input: {status.input_available ? "OK" : "Off"}
						</span>
					</div>
					{status.hint && (
						<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
							{status.hint}
						</div>
					)}
				</div>
			)}

			{/* Granular Permissions & Window Inventory */}
			<div className="v2-card" style={{ padding: 8, gap: 6 }}>
				<div style={{ fontSize: 11.5, fontWeight: 600 }}>
					Permissões Granulares Computer Use
				</div>
				<div
					style={{ display: "flex", flexWrap: "wrap", gap: 8, fontSize: 11 }}
				>
					{[
						["allow_screenshot", "Tela"],
						["allow_click", "Clique"],
						["allow_type", "Texto"],
						["allow_key", "Teclas"],
						["allow_open_app", "Abrir Apps"],
					].map(([k, lbl]) => (
						<label
							key={k}
							style={{ display: "inline-flex", alignItems: "center", gap: 3 }}
						>
							<input
								type="checkbox"
								checked={
									policy[
										k as
											| "allow_screenshot"
											| "allow_click"
											| "allow_type"
											| "allow_key"
											| "allow_open_app"
									]
								}
								onChange={() =>
									void togglePerm(
										k as
											| "allow_screenshot"
											| "allow_click"
											| "allow_type"
											| "allow_key"
											| "allow_open_app",
									)
								}
							/>
							{lbl}
						</label>
					))}
				</div>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						marginTop: 4,
					}}
				>
					<span style={{ fontSize: 11.5 }}>Janelas ({windows.length})</span>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={async () => {
							const res = await listComputerWindows().catch(() => ({
								windows: [],
							}));
							setWindows(res.windows || []);
						}}
					>
						Listar Janelas
					</button>
				</div>
				{windows.length > 0 && (
					<div style={{ fontSize: 11, color: "var(--v2-muted)" }}>
						{windows.slice(0, 8).map((w, i) => (
							<span
								key={i}
								className="v2-badge"
								style={{ marginRight: 4, marginBottom: 4 }}
							>
								{w.title}
							</span>
						))}
					</div>
				)}
			</div>

			{error && <div className="v2-toast err">{error}</div>}
			{message && <div className="v2-toast">{message}</div>}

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
						alt="Screenshot do desktop"
						style={{ width: "100%", display: "block", cursor: "crosshair" }}
						onClick={(e) => {
							const rect = e.currentTarget.getBoundingClientRect();
							const nx = e.currentTarget.naturalWidth || 1280;
							const ny = e.currentTarget.naturalHeight || 800;
							const x = Math.round(((e.clientX - rect.left) / rect.width) * nx);
							const y = Math.round(((e.clientY - rect.top) / rect.height) * ny);
							void runAction({ action: "click", x, y }, `Clique (${x},${y})`);
						}}
					/>
				</div>
			)}

			<div style={{ display: "flex", gap: 6 }}>
				<input
					className="v2-input"
					placeholder="Digitar no aplicativo ativo…"
					value={typeText}
					onChange={(e) => setTypeText(e.target.value)}
				/>
				<button
					type="button"
					className="v2-icon-btn primary"
					disabled={busy || !typeText}
					onClick={() => {
						void runAction({ action: "type", text: typeText }, "Texto enviado");
						setTypeText("");
					}}
				>
					Digitar
				</button>
			</div>

			<div style={{ display: "flex", gap: 6 }}>
				<input
					className="v2-input"
					placeholder="Abrir app (ex.: Safari, Terminal)"
					value={appName}
					onChange={(e) => setAppName(e.target.value)}
				/>
				<button
					type="button"
					className="v2-icon-btn"
					disabled={busy || !appName.trim()}
					onClick={() =>
						void runAction(
							{ action: "open_app", app_name: appName.trim() },
							"App aberto",
						)
					}
				>
					Abrir App
				</button>
			</div>

			<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
				<button
					type="button"
					className="v2-mini-btn"
					onClick={() =>
						void runAction({ action: "active_window" }, "Janela ativa")
					}
				>
					Janela Ativa
				</button>
				<button
					type="button"
					className="v2-mini-btn"
					onClick={() =>
						void runAction({ action: "key", key: "enter" }, "Enter")
					}
				>
					⏎ Enter
				</button>
				<button
					type="button"
					className="v2-mini-btn"
					onClick={() =>
						void runAction({ action: "key", key: "escape" }, "Esc")
					}
				>
					Esc
				</button>
			</div>
		</div>
	);
}
