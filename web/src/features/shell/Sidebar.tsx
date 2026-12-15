import { useMemo, useState } from "react";
import { Mascot, type RunState } from "../../Mascot";
import type { TeamCompletion } from "../../team-activity";
import type { Bot, FolderItem, Group } from "../../types";
import { type MascotHandoff, WorkspaceLife } from "../../WorkspaceLife";
import { WorkspaceIcon } from "./WorkspaceIcon";

type FilterTab = "all" | "unread" | "folders";

// Display only real visible parent relationships. Orphaned or filtered child
// teams remain reachable, and no group can be rendered twice.
export function orderWorkspaceGroups(groups: Group[]) {
	const visible = new Set(groups.map((g) => g.id));
	const sectors = new Set(
		groups.filter((g) => g.kind === "sector").map((g) => g.id),
	);
	const children = new Map<string, Group[]>();
	const roots: Group[] = [];
	for (const g of groups) {
		if (
			g.kind !== "sector" &&
			g.parent_id &&
			g.parent_id !== g.id &&
			visible.has(g.parent_id) &&
			sectors.has(g.parent_id)
		) {
			const bucket = children.get(g.parent_id) || [];
			bucket.push(g);
			children.set(g.parent_id, bucket);
		} else roots.push(g);
	}
	return roots.flatMap((group) => [
		{ group, depth: 0 },
		...(children.get(group.id) || []).map((child) => ({
			group: child,
			depth: 1,
		})),
	]);
}

export function Sidebar({
	bots,
	groups,
	folders,
	unreadCounts,
	activeChannelId,
	onSelectChannel,
	onNewBot,
	onEditBot,
	onNewGroup,
	onCreateFolder,
	onDeleteFolder,
	teamCompletion,
	handoff,
	openOnMobile,
	onCloseMobile,
}: {
	bots: Bot[];
	groups: Group[];
	folders: FolderItem[];
	unreadCounts: Record<string, number>;
	activeChannelId: string;
	onSelectChannel: (channelId: string) => void;
	onNewBot: () => void;
	onEditBot: (bot: Bot) => void;
	onNewGroup: () => void;
	onCreateFolder: (name: string, color: string) => Promise<void>;
	onDeleteFolder: (folderId: string) => Promise<void>;
	teamCompletion: TeamCompletion | null;
	handoff: MascotHandoff | null;
	openOnMobile?: boolean;
	onCloseMobile?: () => void;
}) {
	const [query, setQuery] = useState("");
	const [tab, setTab] = useState<FilterTab>("all");
	const [creatingFolder, setCreatingFolder] = useState(false);
	const [folderName, setFolderName] = useState("");
	const [folderColor, setFolderColor] = useState("#00d084");

	const visibleBots = useMemo(() => {
		const q = query.trim().toLowerCase();
		return bots.filter((b) => {
			if (b.hidden) return false;
			if (tab === "unread" && !(unreadCounts[b.id] > 0)) return false;
			if (!q) return true;
			return (
				b.name.toLowerCase().includes(q) ||
				b.nickname.toLowerCase().includes(q) ||
				(b.role || "").toLowerCase().includes(q) ||
				(b.provider_id || "").toLowerCase().includes(q)
			);
		});
	}, [bots, query, tab, unreadCounts]);

	const visibleGroups = useMemo(() => {
		const q = query.trim().toLowerCase();
		return groups.filter((g) => {
			if (tab === "unread" && !(unreadCounts[g.id] > 0)) return false;
			if (!q) return true;
			return (
				g.name.toLowerCase().includes(q) ||
				(g.context || "").toLowerCase().includes(q)
			);
		});
	}, [groups, query, tab, unreadCounts]);

	const lifeBots = useMemo(
		() =>
			bots.slice(0, 8).map((b) => ({
				id: b.id,
				name: b.name,
				personality: b.personality,
				state: (b.presence === "working"
					? "working"
					: b.presence === "thinking"
						? "thinking"
						: "idle") as RunState,
			})),
		[bots],
	);

	const renderBotRow = (b: Bot) => {
		const unread = unreadCounts[b.id] || 0;
		const isWorking = b.presence === "working" || b.presence === "thinking";
		const providerLabel =
			b.provider_id && b.provider_id !== "ciatto_ai" ? b.provider_id : "ciatto";
		const modelShort = b.model_id ? b.model_id.split("/").pop() : "";
		return (
			<div
				key={b.id}
				className={`v2-channel-row ${activeChannelId === b.id ? "is-current" : ""}`}
			>
				<button
					type="button"
					className={`v2-channel-btn ${activeChannelId === b.id ? "is-active" : ""}`}
					aria-current={activeChannelId === b.id ? "page" : undefined}
					onClick={() => {
						onSelectChannel(b.id);
						onCloseMobile?.();
					}}
				>
					<Mascot
						seed={b.id}
						compact
						state={
							b.presence === "thinking"
								? "thinking"
								: isWorking
									? "working"
									: "idle"
						}
						personality={b.personality}
					/>
					<span className="v2-channel-meta">
						<strong>{b.name}</strong>
						<small>
							@{b.nickname} · {providerLabel}
							{modelShort ? ` / ${modelShort}` : ""}
						</small>
					</span>
					{unread > 0 ? (
						<span className="v2-unread-badge">{unread}</span>
					) : isWorking ? (
						<span
							className="v2-channel-presence"
							aria-label="Em execução"
							title="Em execução"
						/>
					) : null}
				</button>
				<button
					type="button"
					className="v2-mini-btn v2-channel-edit"
					aria-label={`Configurar ${b.name}`}
					title={`Configurar ${b.name}`}
					onClick={() => onEditBot(b)}
				>
					<WorkspaceIcon name="settings" size={15} />
				</button>
			</div>
		);
	};

	const handleFolderSubmit = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!folderName.trim()) return;
		await onCreateFolder(folderName.trim(), folderColor);
		setFolderName("");
		setCreatingFolder(false);
	};

	return (
		<aside
			className={`v2-sidebar ${openOnMobile ? "is-open" : ""}`}
			aria-label="Canais e bots"
		>
			<div className="v2-sidebar-top">
				<div className="v2-brand-title">Conversas</div>
				<div className="v2-sidebar-actions">
					<button
						type="button"
						className="v2-icon-btn v2-icon-only v2-sidebar-close"
						aria-label="Fechar conversas"
						onClick={onCloseMobile}
					>
						<WorkspaceIcon name="close" />
					</button>
					<button
						type="button"
						className="v2-icon-btn v2-icon-only"
						aria-label="Criar agente"
						onClick={onNewBot}
						title="Criar novo bot"
					>
						<WorkspaceIcon name="plus" />
					</button>
					<button
						type="button"
						className="v2-icon-btn v2-icon-only"
						onClick={onNewGroup}
						title="Criar grupo/sala"
						aria-label="Criar grupo ou setor"
					>
						<WorkspaceIcon name="users" />
					</button>
				</div>
			</div>

			<input
				type="search"
				className="v2-search-input"
				aria-label="Filtrar conversas"
				placeholder="Buscar agentes e equipes…"
				value={query}
				onChange={(e) => setQuery(e.target.value)}
			/>

			<div className="v2-tabs-row" role="tablist">
				<button
					type="button"
					className={`v2-tab-btn ${tab === "all" ? "is-active" : ""}`}
					onClick={() => setTab("all")}
				>
					Todos
				</button>
				<button
					type="button"
					className={`v2-tab-btn ${tab === "unread" ? "is-active" : ""}`}
					onClick={() => setTab("unread")}
				>
					Não lidas
				</button>
				<button
					type="button"
					className={`v2-tab-btn ${tab === "folders" ? "is-active" : ""}`}
					onClick={() => setTab("folders")}
				>
					Pastas
				</button>
			</div>

			{tab === "folders" && (
				<div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
					<button
						type="button"
						className="v2-icon-btn"
						onClick={() => setCreatingFolder((v) => !v)}
					>
						{creatingFolder ? "Cancelar" : "+ Nova Pasta"}
					</button>
					{creatingFolder && (
						<form
							onSubmit={handleFolderSubmit}
							style={{ display: "flex", gap: 6 }}
						>
							<input
								className="v2-input"
								placeholder="Nome da pasta"
								value={folderName}
								onChange={(e) => setFolderName(e.target.value)}
							/>
							<input
								type="color"
								value={folderColor}
								onChange={(e) => setFolderColor(e.target.value)}
								style={{
									width: 34,
									height: 34,
									padding: 2,
									borderRadius: 8,
									border: "1px solid var(--v2-border)",
								}}
							/>
							<button type="submit" className="v2-icon-btn primary">
								OK
							</button>
						</form>
					)}
				</div>
			)}

			<div className="v2-channel-list">
				{tab === "folders" ? (
					<>
						{folders.map((f) => {
							const members = visibleBots.filter((b) => b.folder_id === f.id);
							return (
								<div key={f.id} className="v2-folder-group">
									<div className="v2-folder-head">
										<span
											style={{
												width: 8,
												height: 8,
												borderRadius: 99,
												background: f.color || "#00d084",
											}}
										/>
										<span style={{ flex: 1 }}>{f.name}</span>
										<small style={{ color: "var(--v2-muted)" }}>
											{members.length}
										</small>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={() => void onDeleteFolder(f.id)}
											title="Excluir pasta"
										>
											×
										</button>
									</div>
									{members.map(renderBotRow)}
								</div>
							);
						})}
						<div className="v2-section-hd">
							<span>Sem pasta</span>
						</div>
						{visibleBots.filter((b) => !b.folder_id).map(renderBotRow)}
					</>
				) : (
					<>
						<div className="v2-section-hd">
							<span>Agentes</span>
							<small>{visibleBots.length}</small>
						</div>
						{visibleBots.length === 0 ? (
							<div
								style={{
									fontSize: 12,
									color: "var(--v2-muted)",
									padding: "6px 8px",
								}}
							>
								Nenhum bot encontrado.
							</div>
						) : (
							visibleBots.map(renderBotRow)
						)}

						{visibleGroups.length > 0 && (
							<>
								<div className="v2-section-hd">
									<span>Equipes e setores</span>
									<small>{visibleGroups.length}</small>
								</div>
								{orderWorkspaceGroups(visibleGroups).map(
									({ group: g, depth }) => {
										const unread = unreadCounts[g.id] || 0;
										return (
											<button
												key={g.id}
												type="button"
												className={`v2-channel-btn ${activeChannelId === g.id ? "is-active" : ""} ${depth ? "v2-group-child" : ""}`}
												aria-current={
													activeChannelId === g.id ? "page" : undefined
												}
												onClick={() => {
													onSelectChannel(g.id);
													onCloseMobile?.();
												}}
											>
												<span className="v2-group-avatar">
													<WorkspaceIcon
														name={g.kind === "sector" ? "folder" : "users"}
														size={18}
													/>
												</span>
												<span className="v2-channel-meta">
													<strong>{g.name}</strong>
													<small>
														{g.kind === "sector" ? "Setor · " : ""}
														{g.members.length} membros
													</small>
												</span>
												{unread > 0 ? (
													<span className="v2-unread-badge">{unread}</span>
												) : null}
											</button>
										);
									},
								)}
							</>
						)}
					</>
				)}
			</div>

			<details className="v2-team-activity">
				<summary>
					<WorkspaceIcon name="building" size={16} /> Atividade da equipe{" "}
					<WorkspaceIcon name="chevron" size={14} />
				</summary>
				<WorkspaceLife
					bots={lifeBots}
					completion={teamCompletion}
					enabled={lifeBots.length > 0}
					blocked={false}
					channel={activeChannelId}
					handoff={handoff}
				/>
			</details>
		</aside>
	);
}
