import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useCallback, useEffect, useId, useState } from "react";
import {
	exportInstanceJson,
	importGrokZipFile,
	importInstanceZipFile,
	installMarketplaceListing,
	listMarketplace,
	listMarketplaceInstalls,
	publishMarketplaceListing,
} from "../../api";
import type {
	Bot,
	MarketplaceInstall,
	MarketplaceListing,
	Skill,
} from "../../types";

export function MarketplacePanel({
	bots,
	skills,
	initialSlug,
	onInstalled,
}: {
	bots: Bot[];
	skills: Skill[];
	initialSlug?: string;
	onInstalled: () => Promise<void>;
}) {
	const publishId = useId();
	const [tab, setTab] = useState<
		"catalog" | "installs" | "publish" | "transfer"
	>("catalog");
	const [kindFilter, setKindFilter] = useState<string>("");
	const [query, setQuery] = useState("");
	const [listings, setListings] = useState<MarketplaceListing[]>([]);
	const [installs, setInstalls] = useState<MarketplaceInstall[]>([]);
	const [selected, setSelected] = useState<MarketplaceListing | null>(null);
	const [targetBotId, setTargetBotId] = useState(bots[0]?.id || "ciatto");
	const [status, setStatus] = useState("");
	const [error, setError] = useState("");
	const [busy, setBusy] = useState(false);

	// Publish form
	const [pubKind, setPubKind] = useState("agent");
	const [pubBotId, setPubBotId] = useState(bots[0]?.id || "");
	const [pubSkillId, setPubSkillId] = useState(skills[0]?.id || "");
	const [pubTitle, setPubTitle] = useState("");
	const [pubSummary, setPubSummary] = useState("");
	const [pubVisibility, setPubVisibility] = useState("public");
	const [pubLinks, setPubLinks] = useState<{
		share: string;
		deep: string;
	} | null>(null);

	// Transfer options
	const [includeHistory, setIncludeHistory] = useState(true);

	const loadData = useCallback(async () => {
		try {
			const [cat, inst] = await Promise.all([
				listMarketplace({ kind: kindFilter, q: query }),
				listMarketplaceInstalls(),
			]);
			setListings(cat.listings || []);
			setInstalls(inst.installs || []);
			if (initialSlug) {
				const hit = (cat.listings || []).find(
					(l) => l.slug === initialSlug || l.id === initialSlug,
				);
				if (hit) {
					setSelected(hit);
				}
			}
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Erro ao carregar Marketplace.",
			);
		}
	}, [kindFilter, query, initialSlug]);

	useEffect(() => {
		void loadData();
	}, [loadData]);

	const openListing = (item: MarketplaceListing) => {
		setSelected(item);
		setError("");
		setStatus("");
	};

	const handleInstall = async () => {
		if (!selected || selected.manifest?.mcp || (selected.manifest?.required_permissions?.length ?? 0) > 0) return;
		setBusy(true);
		setError("");
		setStatus("");
		try {
			const res = await installMarketplaceListing(selected.slug, {
				target_bot_id: selected.manifest?.template ? "" : targetBotId,
				granted_permissions: [],
				auto_update: false,
			});
			setStatus(`Importado para revisão: ${res.listing_slug} (${res.install_id}). Ative o agente e as skills após revisar o conteúdo.`);
			await loadData();
			await onInstalled();
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha na instalação.");
		} finally {
			setBusy(false);
		}
	};

	const handlePublish = async () => {
		setBusy(true);
		setError("");
		setStatus("");
		try {
			const res = await publishMarketplaceListing({
				kind: pubKind,
				title: pubTitle || undefined,
				summary: pubSummary || undefined,
				visibility: pubVisibility,
				price_cents: 0,
				bot_id:
					pubKind === "agent" || pubKind === "template" ? pubBotId : undefined,
				skill_id: pubKind === "skill" ? pubSkillId : undefined,
			});
			setPubLinks({ share: res.share_url, deep: res.deep_link_uri });
			setStatus(`Publicado: ${res.listing.title}`);
			await loadData();
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha ao publicar.");
		} finally {
			setBusy(false);
		}
	};

	const handleExportInstance = async () => {
		setBusy(true);
		setError("");
		setStatus("");
		try {
			const res = await exportInstanceJson(includeHistory);
			const bin = atob(res.zip_base64);
			const bytes = new Uint8Array(bin.length);
			for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
			const blob = new Blob([bytes], { type: "application/zip" });
			const url = URL.createObjectURL(blob);
			const a = document.createElement("a");
			a.href = url;
			a.download = res.file_name;
			a.click();
			URL.revokeObjectURL(url);
			setStatus(
				`Instância exportada (${res.bot_count} bots, ${res.skill_count} skills, ${res.message_count} msgs).`,
			);
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha na exportação.");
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
						flexWrap: "wrap",
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>Marketplace</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							Instale Apps MCP + Skills com controle de permissões, templates
							por função, pacotes versionados e importadores portáteis.
						</p>
					</div>
					<div style={{ display: "flex", gap: 6, flexWrap: "wrap" }}>
						<button
							type="button"
							className={`v2-btn ${tab === "catalog" ? "v2-btn-primary" : ""}`}
							aria-pressed={tab === "catalog"}
							onClick={() => setTab("catalog")}
						>
							Explorar ({listings.length})
						</button>
						<button
							type="button"
							className={`v2-btn ${tab === "installs" ? "v2-btn-primary" : ""}`}
							aria-pressed={tab === "installs"}
							onClick={() => setTab("installs")}
						>
							Instalados ({installs.length})
						</button>
						<button
							type="button"
							className={`v2-btn ${tab === "publish" ? "v2-btn-primary" : ""}`}
							aria-pressed={tab === "publish"}
							onClick={() => setTab("publish")}
						>
							Publicar & Links
						</button>
						<button
							type="button"
							className={`v2-btn ${tab === "transfer" ? "v2-btn-primary" : ""}`}
							aria-pressed={tab === "transfer"}
							onClick={() => setTab("transfer")}
						>
							Importar e exportar
						</button>
					</div>
				</div>

				{error && (
					<div className="cb-error" role="alert">
						{error}
					</div>
				)}
				{status && (
					<div
						style={{
							padding: "10px 14px",
							borderRadius: 10,
							background: "rgba(0,208,132,0.12)",
							border: "1px solid rgba(0,208,132,0.3)",
							fontSize: 13,
						}}
					>
						{status}
					</div>
				)}

				{tab === "catalog" && (
					<>
						<div className="v2-card v2-marketplace-filters">
							<input
								type="search"
								className="v2-input"
								aria-label="Buscar na loja"
								placeholder="Buscar apps, agentes e skills…"
								value={query}
								onChange={(e) => setQuery(e.target.value)}
							/>
							<div
								className="v2-marketplace-categories"
								aria-label="Categorias"
							>
								{[
									["", "Todos"],
									["app", "Apps (MCP+Skills)"],
									["template", "Templates"],
									["skill_pack", "Skill Packs"],
									["skill", "Skills"],
									["agent", "Agentes"],
								].map(([val, label]) => (
									<button
										key={val}
										type="button"
										className={`v2-btn ${kindFilter === val ? "v2-btn-primary" : ""}`}
										aria-pressed={kindFilter === val}
										onClick={() => setKindFilter(val)}
									>
										{label}
									</button>
								))}
							</div>
						</div>

						{selected && (
							<div
								className="v2-card"
								style={{ borderColor: "var(--v2-accent)" }}
							>
								<div
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "flex-start",
										gap: 12,
									}}
								>
									<div>
										<div
											style={{ display: "flex", gap: 8, alignItems: "center" }}
										>
											<strong style={{ fontSize: 16 }}>{selected.title}</strong>
											<span className="v2-badge">{selected.kind}</span>
											<span className="v2-badge">v{selected.version}</span>
											{selected.price_cents > 0 ? (
												<span className="v2-badge">
													Indisponível nesta edição
												</span>
											) : (
												<span className="v2-badge">Gratuito</span>
											)}
										</div>
										<p style={{ margin: "6px 0", fontSize: 13 }}>
											{selected.description || selected.summary}
										</p>
										<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
											Deep link: <code>{selected.deep_link_uri}</code> · Web:{" "}
											<code>{selected.share_url}</code>
										</div>
									</div>
									<button
										type="button"
										className="v2-mini-btn"
										onClick={() => setSelected(null)}
									>
										×
									</button>
								</div>

								{selected.manifest?.mcp && (
									<div
										style={{
											marginTop: 10,
											padding: 10,
											borderRadius: 10,
											background: "var(--v2-surface-2)",
											fontSize: 12,
										}}
									>
										<strong>MCP App: {selected.manifest.mcp.name}</strong> (
										{selected.manifest.mcp.tools.join(", ")})
									</div>
								)}

								{(selected.manifest?.mcp || (selected.manifest?.required_permissions?.length ?? 0) > 0) && (
									<p role="status">Este pacote exige configuração manual em Integrações. Nenhuma conexão ou permissão é criada pelo Marketplace.</p>
								)}

								<div
									style={{
										marginTop: 12,
										display: "flex",
										gap: 8,
										alignItems: "center",
										flexWrap: "wrap",
									}}
								>
									{!selected.manifest?.template && (
										<select
											className="v2-select"
											style={{ maxWidth: 260 }}
											value={targetBotId}
											onChange={(e) => setTargetBotId(e.target.value)}
										>
											<option value="">Workspace inteiro</option>
											{bots.map((b) => (
												<option key={b.id} value={b.id}>
													{b.name} (@{b.nickname})
												</option>
											))}
										</select>
									)}
									<button
										type="button"
										className="v2-btn v2-btn-primary"
										disabled={busy || !!selected.manifest?.mcp || (selected.manifest?.required_permissions?.length ?? 0) > 0}
										onClick={() => void handleInstall()}
									>
										{busy
											? "Instalando…"
											: selected.kind === "template"
												? "Criar Agente deste Template"
												: "Instalar no Workspace"}
									</button>
								</div>
							</div>
						)}

						<div
							style={{
								display: "grid",
								gridTemplateColumns:
									"repeat(auto-fill, minmax(min(100%, 280px), 1fr))",
								gap: 12,
							}}
						>
							{!error && listings.length === 0 && (
								<div className="v2-marketplace-empty">
									<strong>Nenhum item para exibir</strong>
									<p>
										{query || kindFilter
											? "Experimente outra busca ou categoria."
											: "Os apps, agentes e skills disponíveis aparecerão aqui."}
									</p>
									{(query || kindFilter) && (
										<button
											type="button"
											className="v2-btn"
											onClick={() => {
												setQuery("");
												setKindFilter("");
											}}
										>
											Limpar filtros
										</button>
									)}
								</div>
							)}
							{listings.map((item) => (
								<div
									key={item.id}
									className="v2-card"
									style={{ display: "flex", flexDirection: "column", gap: 8 }}
								>
									<div
										style={{
											display: "flex",
											justifyContent: "space-between",
											alignItems: "center",
											gap: 6,
										}}
									>
										<strong style={{ fontSize: 14 }}>{item.title}</strong>
										<span className="v2-badge">{item.kind}</span>
									</div>
									<div
										style={{ fontSize: 12, color: "var(--v2-muted)", flex: 1 }}
									>
										{item.summary}
									</div>
									<div
										style={{
											display: "flex",
											justifyContent: "space-between",
											alignItems: "center",
											fontSize: 11,
											color: "var(--v2-muted)",
										}}
									>
										<span>
											{item.category} · v{item.version}
										</span>
										<span>
											★ {item.rating_avg.toFixed(1)} · {item.install_count}{" "}
											inst.
										</span>
									</div>
									<button
										type="button"
										className="v2-btn"
										onClick={() => openListing(item)}
									>
										Detalhes & Instalar
									</button>
								</div>
							))}
						</div>
					</>
				)}

				{tab === "installs" && (
					<div
						className="v2-card"
						style={{ display: "flex", flexDirection: "column", gap: 10 }}
					>
						<h3 style={{ margin: 0 }}>
							Itens Instalados & Proteção contra Edição Local
						</h3>
						{installs.length === 0 ? (
							<div style={{ fontSize: 13, color: "var(--v2-muted)" }}>
								Nenhum item do Marketplace instalado ainda.
							</div>
						) : (
							installs.map((inst) => (
								<div
									key={inst.id}
									className="v2-provider-card"
									style={{ padding: 12 }}
								>
									<div
										style={{
											display: "flex",
											justifyContent: "space-between",
											alignItems: "center",
											gap: 10,
											flexWrap: "wrap",
										}}
									>
										<div>
											<strong>{inst.title || inst.slug}</strong>{" "}
											<span className="v2-badge">
												v{inst.installed_version}
											</span>{" "}
											{inst.local_modified && (
												<span
													className="v2-badge"
													style={{ borderColor: "#f59e0b", color: "#f59e0b" }}
												>
													Modificado localmente (Protegido)
												</span>
											)}
											<div
												style={{
													fontSize: 12,
													color: "var(--v2-muted)",
													marginTop: 4,
												}}
											>
												Bot alvo: {inst.target_bot_id || "Workspace"} · Última
												versão: v{inst.latest_version}
											</div>
										</div>
										<span className="v2-badge">Atualização mediante revisão manual</span>
									</div>
								</div>
							))
						)}
					</div>
				)}

				{tab === "publish" && (
					<div
						className="v2-card"
						style={{ display: "flex", flexDirection: "column", gap: 12 }}
					>
						<h3 style={{ margin: 0 }}>
							Publicar Agente ou Skill no Marketplace
						</h3>
						<div className="v2-grid-2">
							<div>
								<label htmlFor={publishId + "-kind"} className="v2-field-label">
									Tipo
								</label>
								<select
									id={publishId + "-kind"}
									className="v2-select"
									value={pubKind}
									onChange={(e) => setPubKind(e.target.value)}
								>
									<option value="agent">Agente Compartilhável</option>
									<option value="template">Template de Atividade</option>
									<option value="skill">Skill</option>
								</select>
							</div>
							{(pubKind === "agent" || pubKind === "template") && (
								<div>
									<label
										htmlFor={publishId + "-bot"}
										className="v2-field-label"
									>
										Bot Base
									</label>
									<select
										id={publishId + "-bot"}
										className="v2-select"
										value={pubBotId}
										onChange={(e) => setPubBotId(e.target.value)}
									>
										{bots.map((b) => (
											<option key={b.id} value={b.id}>
												{b.name} (@{b.nickname})
											</option>
										))}
									</select>
								</div>
							)}
							{pubKind === "skill" && (
								<div>
									<label
										htmlFor={publishId + "-skill"}
										className="v2-field-label"
									>
										Skill Base
									</label>
									<select
										id={publishId + "-skill"}
										className="v2-select"
										value={pubSkillId}
										onChange={(e) => setPubSkillId(e.target.value)}
									>
										{skills.map((s) => (
											<option key={s.id} value={s.id}>
												{s.name}
											</option>
										))}
									</select>
								</div>
							)}
						</div>
						<div className="v2-grid-2">
							<div>
								<label
									htmlFor={publishId + "-title"}
									className="v2-field-label"
								>
									Título Público
								</label>
								<input
									id={publishId + "-title"}
									className="v2-input"
									value={pubTitle}
									onChange={(e) => setPubTitle(e.target.value)}
									placeholder="Ex: Especialista Fiscal v2"
								/>
							</div>
							<div>
								<span className="v2-field-label">
									Visibilidade · publicação gratuita
								</span>
								<div style={{ display: "flex", gap: 6 }}>
									<select
										aria-label="Visibilidade"
										className="v2-select"
										value={pubVisibility}
										onChange={(e) => setPubVisibility(e.target.value)}
									>
										<option value="public">Público</option>
										<option value="unlisted">Link Compartilhável</option>
										<option value="workspace">Somente Workspace</option>
									</select>

								</div>
							</div>
						</div>
						<div>
							<label
								htmlFor={publishId + "-summary"}
								className="v2-field-label"
							>
								Resumo
							</label>
							<input
								id={publishId + "-summary"}
								className="v2-input"
								value={pubSummary}
								onChange={(e) => setPubSummary(e.target.value)}
								placeholder="O que este item resolve..."
							/>
						</div>
						<button
							type="button"
							className="v2-btn v2-btn-primary"
							disabled={busy}
							onClick={() => void handlePublish()}
						>
							{busy ? "Publicando…" : "Publicar & Gerar Deep Link"}
						</button>
						{pubLinks && (
							<div
								style={{
									padding: 10,
									borderRadius: 10,
									background: "var(--v2-surface-2)",
									fontSize: 12,
								}}
							>
								<div>
									Link Web: <code>{pubLinks.share}</code>
								</div>
								<div>
									Deep Link App: <code>{pubLinks.deep}</code>
								</div>
							</div>
						)}
					</div>
				)}

				{tab === "transfer" && (
					<div className="v2-grid-2">
						<div
							className="v2-card"
							style={{ display: "flex", flexDirection: "column", gap: 10 }}
						>
							<h3 style={{ margin: 0 }}>Importar Agente do Grok Bot (.zip)</h3>
							<p style={{ margin: 0, fontSize: 12, color: "var(--v2-muted)" }}>
								Importa pacotes ZIP com <code>agent.json</code>/
								<code>bot.yaml</code>, <code>SOUL.md</code> e pasta{" "}
								<code>skills/</code> diretamente para este workspace.
							</p>
							<input
								type="file"
								className="v2-file-input"
								disabled={busy}
								aria-label="Importar agente ZIP"
								accept=".zip,application/zip"
								onChange={(e) => {
									const file = e.target.files?.[0];
									if (!file) return;
									setBusy(true);
									setError("");
									void importGrokZipFile(file)
										.then(async (res) => {
											setStatus(
												`Agente "${res.bot.name}" (@${res.bot.nickname}) importado com ${res.skills.length} skill(s).`,
											);
											await onInstalled();
										})
										.catch((err) =>
											setError(
												err instanceof Error
													? err.message
													: "Erro ao importar ZIP.",
											),
										)
										.finally(() => setBusy(false));
								}}
							/>
						</div>

						<div
							className="v2-card"
							style={{ display: "flex", flexDirection: "column", gap: 10 }}
						>
							<h3 style={{ margin: 0 }}>Transferência Portátil de Instância</h3>
							<label
								style={{
									display: "flex",
									alignItems: "center",
									gap: 6,
									fontSize: 12,
								}}
							>
								<input
									type="checkbox"
									checked={includeHistory}
									onChange={(e) => setIncludeHistory(e.target.checked)}
								/>
								Incluir histórico opcional de mensagens
							</label>
							<button
								type="button"
								className="v2-btn v2-btn-primary"
								disabled={busy}
								onClick={() => void handleExportInstance()}
							>
								<WorkspaceIcon name="save" size={16} /> Exportar instância
								(.zip)
							</button>
							<div style={{ fontSize: 12, marginTop: 4 }}>
								Importar pacote de outro servidor AgentBot:
							</div>
							<input
								type="file"
								className="v2-file-input"
								disabled={busy}
								aria-label="Importar instância ZIP"
								accept=".zip,application/zip"
								onChange={(e) => {
									const file = e.target.files?.[0];
									if (!file) return;
									setBusy(true);
									setError("");
									void importInstanceZipFile(file)
										.then(async (res) => {
											setStatus(
												`Instância restaurada: ${res.imported_bots} bots, ${res.imported_skills} skills, ${res.imported_messages} mensagens.`,
											);
											await onInstalled();
										})
										.catch((err) =>
											setError(
												err instanceof Error
													? err.message
													: "Erro ao restaurar instância.",
											),
										)
										.finally(() => setBusy(false));
								}}
							/>
						</div>
					</div>
				)}
			</div>
		</div>
	);
}
