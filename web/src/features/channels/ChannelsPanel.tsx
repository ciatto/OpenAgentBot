import { useEffect, useState } from "react";
import {
	deleteExternalChannel,
	listExternalChannelMessages,
	listExternalChannels,
	saveExternalChannel,
	testExternalChannel,
} from "../../api";
import type { Bot, ExternalChannel, ExternalMessage } from "../../types";

const PLATFORMS: Array<{
	id: "whatsapp" | "telegram" | "discord" | "slack";
	title: string;
	hint: string;
}> = [
	{
		id: "whatsapp",
		title: "WhatsApp Cloud API",
		hint: "Meta Graph API · Token + Phone Number ID + App Secret",
	},
	{
		id: "telegram",
		title: "Telegram Bot",
		hint: "BotFather Token + Webhook Secret",
	},
	{
		id: "discord",
		title: "Discord Bot / Webhook",
		hint: "Bot Token ou Incoming Webhook URL",
	},
	{
		id: "slack",
		title: "Slack Events & Bot",
		hint: "Bot xoxb Token + Signing Secret",
	},
];

export function ChannelsPanel({
	bots,
	initialChannels,
}: {
	bots: Bot[];
	initialChannels?: ExternalChannel[];
}) {
	const [channels, setChannels] = useState<ExternalChannel[]>(
		initialChannels ?? [],
	);
	const [showAdd, setShowAdd] = useState(false);
	const [form, setForm] = useState({
		platform: "whatsapp",
		label: "",
		bot_id: bots[0]?.id || "ciatto",
		token: "",
		signing_secret: "",
		verify_token: "",
		phone_number_id: "",
		target_channel_id: "",
		endpoint_url: "",
		owner_external_id: "",
		allow_delegation: false,
	});
	const [selectedId, setSelectedId] = useState("");
	const [logs, setLogs] = useState<ExternalMessage[]>([]);
	const [testRecipient, setTestRecipient] = useState("");
	const [busy, setBusy] = useState(false);
	const [message, setMessage] = useState("");
	const [error, setError] = useState("");

	const load = async () => {
		try {
			const res = await listExternalChannels();
			setChannels(res.channels || []);
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Erro ao listar canais externos.",
			);
		}
	};

	useEffect(() => {
		if (!initialChannels) void load();
	}, []);

	const handleSave = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!form.label.trim()) return;
		setBusy(true);
		setError("");
		setMessage("");
		try {
			const res = await saveExternalChannel(form);
			setShowAdd(false);
			setForm((prev) => ({
				...prev,
				label: "",
				token: "",
				signing_secret: "",
			}));
			await load();
			setMessage(
				`Canal ${res.platform} conectado! Webhook: ${res.webhook_url}`,
			);
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao salvar conector.");
		} finally {
			setBusy(false);
		}
	};

	const inspectLogs = async (id: string) => {
		setSelectedId(id);
		const res = await listExternalChannelMessages(id).catch(() => ({
			messages: [],
		}));
		setLogs(res.messages || []);
	};

	return (
		<div className="v2-page">
			<div className="v2-page-inner">
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						gap: 10,
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>Canais externos</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							Atenda clientes e dispare agentes remotamente com registros
							automáticos no CRM e controle de delegação.
						</p>
					</div>
					<button
						type="button"
						className="v2-icon-btn primary"
						onClick={() => setShowAdd((v) => !v)}
					>
						{showAdd ? "Cancelar" : "+ Novo Conector"}
					</button>
				</div>

				{error && <div className="v2-toast err">{error}</div>}
				{message && <div className="v2-toast">{message}</div>}

				{showAdd && (
					<form onSubmit={handleSave} className="v2-card v2-form-grid">
						<div className="v2-form-columns">
							<label>
								Plataforma
								<select
									className="v2-select"
									style={{ maxWidth: "100%" }}
									value={form.platform}
									onChange={(e) =>
										setForm({ ...form, platform: e.target.value })
									}
								>
									{PLATFORMS.map((p) => (
										<option key={p.id} value={p.id}>
											{p.title}
										</option>
									))}
								</select>
							</label>
							<label>
								Nome do canal
								<input
									className="v2-input"
									required
									placeholder="WhatsApp Atendimento"
									value={form.label}
									onChange={(e) => setForm({ ...form, label: e.target.value })}
								/>
							</label>
							<label>
								Bot responsável
								<select
									className="v2-select"
									style={{ maxWidth: "100%" }}
									value={form.bot_id}
									onChange={(e) => setForm({ ...form, bot_id: e.target.value })}
								>
									{bots.map((b) => (
										<option key={b.id} value={b.id}>
											{b.name}
										</option>
									))}
								</select>
							</label>
						</div>

						<div
							style={{
								display: "grid",
								gridTemplateColumns: "1fr 1fr",
								gap: 10,
							}}
						>
							<label>
								Token do Bot / API (criptografado AES-GCM)
								<input
									type="password"
									className="v2-input"
									value={form.token}
									onChange={(e) => setForm({ ...form, token: e.target.value })}
								/>
							</label>
							<label>
								Signing Secret / Webhook Secret
								<input
									type="password"
									className="v2-input"
									value={form.signing_secret}
									onChange={(e) =>
										setForm({ ...form, signing_secret: e.target.value })
									}
								/>
							</label>
						</div>

						<div className="v2-form-columns">
							<label>
								Phone Number ID / Channel ID
								<input
									className="v2-input"
									value={
										form.platform === "whatsapp"
											? form.phone_number_id
											: form.target_channel_id
									}
									onChange={(e) =>
										setForm((prev) =>
											form.platform === "whatsapp"
												? { ...prev, phone_number_id: e.target.value }
												: { ...prev, target_channel_id: e.target.value },
										)
									}
								/>
							</label>
							<label>
								ID do Dono (filtro opcional)
								<input
									className="v2-input"
									placeholder="5511999999999"
									value={form.owner_external_id}
									onChange={(e) =>
										setForm({ ...form, owner_external_id: e.target.value })
									}
								/>
							</label>
							<label>
								Endpoint Webhook de Saída (opcional)
								<input
									className="v2-input"
									placeholder="https://..."
									value={form.endpoint_url}
									onChange={(e) =>
										setForm({ ...form, endpoint_url: e.target.value })
									}
								/>
							</label>
						</div>

						<label style={{ display: "flex", alignItems: "center", gap: 8 }}>
							<input
								type="checkbox"
								checked={form.allow_delegation}
								onChange={(e) =>
									setForm({ ...form, allow_delegation: e.target.checked })
								}
							/>
							Permitir delegação e respostas para terceiros (chat compartilhado)
						</label>

						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={busy}
						>
							Salvar Conector
						</button>
					</form>
				)}

				<div className="v2-grid-cards">
					{PLATFORMS.map((meta) => {
						const list = channels.filter((c) => c.platform === meta.id);
						return (
							<section
								key={meta.id}
								className="v2-card"
								data-platform={meta.id}
							>
								<div>
									<h3>{meta.title}</h3>
									<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
										{meta.hint}
									</div>
								</div>
								{list.length === 0 ? (
									<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
										Nenhum conector configurado.
									</div>
								) : (
									list.map((ch) => (
										<div
											key={ch.id}
											className="v2-card"
											style={{ padding: 10, background: "var(--v2-surface-2)" }}
										>
											<div
												style={{
													display: "flex",
													justifyContent: "space-between",
													alignItems: "center",
												}}
											>
												<strong>{ch.label}</strong>
												<span className={`v2-badge ${ch.enabled ? "ok" : ""}`}>
													{ch.status}
												</span>
											</div>
											<div
												style={{
													fontSize: 11,
													color: "var(--v2-muted)",
													overflowWrap: "anywhere",
												}}
											>
												Webhook: <code>{ch.webhook_url}</code>
											</div>
											<div
												style={{ display: "flex", gap: 6, flexWrap: "wrap" }}
											>
												<button
													type="button"
													className="v2-mini-btn"
													onClick={() => void inspectLogs(ch.id)}
												>
													Mensagens
												</button>
												<button
													type="button"
													className="v2-mini-btn"
													onClick={async () => {
														try {
															await testExternalChannel(
																ch.id,
																testRecipient,
																"Teste de integração AgentBot",
															);
															setMessage(
																`Mensagem teste enviada via ${ch.label}`,
															);
														} catch (e) {
															setError(
																e instanceof Error
																	? e.message
																	: "Falha no envio teste.",
															);
														}
													}}
												>
													Testar envio
												</button>
												<button
													type="button"
													className="v2-mini-btn"
													onClick={async () => {
														await deleteExternalChannel(ch.id);
														setChannels((prev) =>
															prev.filter((x) => x.id !== ch.id),
														);
													}}
												>
													Remover
												</button>
											</div>
										</div>
									))
								)}
							</section>
						);
					})}
				</div>

				<div className="v2-card" style={{ padding: 12 }}>
					<div
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
							gap: 10,
						}}
					>
						<strong>Destinatário para teste rápido</strong>
						<input
							className="v2-input"
							style={{ maxWidth: 280 }}
							placeholder="Telefone / Chat ID"
							value={testRecipient}
							onChange={(e) => setTestRecipient(e.target.value)}
						/>
					</div>
					{selectedId && (
						<div
							style={{
								display: "flex",
								flexDirection: "column",
								gap: 6,
								marginTop: 8,
							}}
						>
							<strong style={{ fontSize: 12.5 }}>
								Histórico recente ({logs.length})
							</strong>
							{logs.map((m) => (
								<div
									key={m.id}
									style={{
										fontSize: 12,
										borderTop: "1px solid var(--v2-border)",
										paddingTop: 6,
									}}
								>
									<span
										className={`v2-badge ${m.direction === "inbound" ? "warn" : "ok"}`}
									>
										{m.direction}
									</span>{" "}
									<strong>{m.sender_name || m.external_chat_id}:</strong>{" "}
									{m.content}
								</div>
							))}
						</div>
					)}
				</div>
			</div>
		</div>
	);
}
