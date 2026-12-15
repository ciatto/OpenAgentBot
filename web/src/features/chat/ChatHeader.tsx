import { useEffect, useId, useMemo, useRef, useState } from "react";
import { Mascot } from "../../Mascot";
import type {
	Bot,
	ContextState,
	Group,
	ProviderCatalog,
	ThreadItem,
} from "../../types";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";

const PROVIDER_LABELS: Record<string, string> = {
	codex: "Codex",
	claude: "Claude Code",
	antigravity: "Gemini (Antigravity)",
	ciatto_ai: "Ciatto AI",
	openai_compat: "OpenAI / Local",
	custom_acp: "ACP Custom",
};

export function ContextRing({
	used,
	windowTokens,
}: {
	used: number;
	windowTokens: number;
}) {
	const pct =
		windowTokens > 0
			? Math.min(100, Math.round((used / windowTokens) * 100))
			: 0;
	const radius = 9;
	const circumference = 2 * Math.PI * radius;
	const offset = circumference - (pct / 100) * circumference;
	const stroke = pct >= 80 ? "var(--v2-warn)" : "var(--v2-accent)";

	return (
		<div
			className="v2-ctx-ring-wrap"
			title={
				windowTokens > 0
					? `${used.toLocaleString()} / ${windowTokens.toLocaleString()} tokens (${pct}%)`
					: "Janela de contexto aguardando medição"
			}
		>
			<svg width="22" height="22" viewBox="0 0 24 24" aria-hidden="true">
				<circle
					cx="12"
					cy="12"
					r={radius}
					fill="none"
					stroke="var(--v2-border-strong)"
					strokeWidth="2.5"
				/>
				<circle
					cx="12"
					cy="12"
					r={radius}
					fill="none"
					stroke={stroke}
					strokeWidth="2.5"
					strokeDasharray={circumference}
					strokeDashoffset={offset}
					strokeLinecap="round"
					transform="rotate(-90 12 12)"
				/>
			</svg>
			<span>{windowTokens > 0 ? `${pct}%` : "Sem medição"}</span>
		</div>
	);
}

export function ChatHeader({
	bot,
	group,
	providers,
	threads,
	activeThreadId,
	contextState,
	pinnedOnly,
	searchQuery,
	sidePanelOpen,
	conversationSidebarOpen = false,
	onToggleMobileSidebar,
	onChangeThread,
	onCreateThread,
	onChangeBotConfig,
	onCompactContext,
	onResetContext,
	onSearchChange,
	onTogglePinnedOnly,
	onToggleSidePanel,
	onEditBot,
	onOpenIntegrations,
}: {
	bot?: Bot;
	group?: Group;
	providers: ProviderCatalog;
	threads: ThreadItem[];
	activeThreadId: string;
	contextState?: ContextState;
	pinnedOnly: boolean;
	searchQuery: string;
	sidePanelOpen: boolean;
	conversationSidebarOpen?: boolean;
	onToggleMobileSidebar: () => void;
	onChangeThread: (threadId: string) => void;
	onCreateThread: () => void;
	onChangeBotConfig: (patch: {
		provider_id?: string;
		provider_account_id?: string;
		model_id?: string;
		reasoning_effort?: string;
	}) => void;
	onCompactContext: () => void;
	onResetContext: () => void;
	onSearchChange: (q: string) => void;
	onTogglePinnedOnly: () => void;
	onToggleSidePanel: () => void;
	onEditBot: (bot: Bot) => void;
	onOpenIntegrations?: () => void;
}) {
	const providerId = bot?.provider_id || "ciatto_ai";
	const accountId = bot?.provider_account_id || "default";
	const modelId = bot?.model_id || "";
	const effort = bot?.reasoning_effort || "";

	const accountsForProvider = useMemo(
		() => providers.accounts.filter((a) => a.provider_id === providerId),
		[providers.accounts, providerId],
	);
	const modelsForProvider = useMemo(
		() => providers.models[providerId] || [],
		[providers.models, providerId],
	);
	const activeModel = modelsForProvider.find((m) => m.id === modelId);
	const [configOpen, setConfigOpen] = useState(false);
	const [searchOpen, setSearchOpen] = useState(false);
	const [toolsOpen, setToolsOpen] = useState(false);
	const toolsId = useId();
	const toolsRef = useRef<HTMLDivElement>(null);
	const toolsTrigger = useRef<HTMLButtonElement>(null);
	useEffect(() => {
		if (!toolsOpen) return;
		const outside = (event: PointerEvent) => {
			if (!toolsRef.current?.contains(event.target as Node)) {
				setToolsOpen(false);
				setConfigOpen(false);
			}
		};
		const escape = (event: KeyboardEvent) => {
			if (event.key === "Escape") {
				setToolsOpen(false);
				setConfigOpen(false);
				toolsTrigger.current?.focus();
			}
		};
		document.addEventListener("pointerdown", outside);
		document.addEventListener("keydown", escape);
		return () => {
			document.removeEventListener("pointerdown", outside);
			document.removeEventListener("keydown", escape);
		};
	}, [toolsOpen]);
	const configRef = useRef<HTMLDivElement>(null);
	useEffect(() => {
		if (!configOpen) return;
		const close = (e: PointerEvent) => {
			if (!configRef.current?.contains(e.target as Node)) setConfigOpen(false);
		};
		const escape = (e: KeyboardEvent) => {
			if (e.key === "Escape") setConfigOpen(false);
		};
		document.addEventListener("pointerdown", close);
		document.addEventListener("keydown", escape);
		return () => {
			document.removeEventListener("pointerdown", close);
			document.removeEventListener("keydown", escape);
		};
	}, [configOpen]);
	useEffect(() => {
		setConfigOpen(false);
		setSearchOpen(false);
		setToolsOpen(false);
	}, [bot?.id, group?.id]);

	return (
		<header className="v2-chat-header v2-centered-header">
			<div className="v2-header-left">
				<button
					type="button"
					className="v2-icon-btn v2-mobile-sidebar-toggle"
					onClick={onToggleMobileSidebar}
					title="Conversas"
					aria-expanded={conversationSidebarOpen}
					aria-label="Abrir conversas"
				>
					<WorkspaceIcon name="menu" />
					<span>Conversas</span>
				</button>
			</div>
			<div className="v2-header-identity">
				{bot ? (
					<>
						<div className="v2-header-avatar" aria-hidden="true">
							<Mascot
								seed={bot.id}
								compact
								state={
									bot.presence === "working"
										? "working"
										: bot.presence === "thinking"
											? "thinking"
											: "idle"
								}
								personality={bot.personality}
							/>
						</div>
						<div className="v2-chat-identity">
							<div className="v2-chat-title">
								<strong>{bot.name}</strong>
							</div>
							{(bot.presence === "working" || bot.presence === "thinking") && (
								<div className="v2-agent-activity" role="status">
									{bot.presence === "working" ? "Trabalhando" : "Pensando"}
								</div>
							)}
						</div>
					</>
				) : group ? (
					<div>
						<strong className="v2-group-title">
							<WorkspaceIcon name="users" /> {group.name}
						</strong>
						<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
							{group.members.length} participantes
						</div>
					</div>
				) : (
					<strong>AgentBot</strong>
				)}
			</div>

			<div className="v2-header-controls">
				<button
					type="button"
					className={`v2-icon-btn v2-icon-only ${searchOpen || searchQuery ? "is-selected" : ""}`}
					aria-label="Buscar mensagens"
					aria-expanded={searchOpen || !!searchQuery}
					title="Buscar mensagens"
					onClick={() => {
						if (searchOpen || searchQuery) {
							setSearchOpen(false);
							onSearchChange("");
						} else setSearchOpen(true);
					}}
				>
					<WorkspaceIcon name="search" />
				</button>
				<button
					type="button"
					className={`v2-icon-btn v2-icon-only ${sidePanelOpen ? "is-selected" : ""}`}
					aria-pressed={sidePanelOpen}
					onClick={onToggleSidePanel}
					aria-label={sidePanelOpen ? "Fechar painel" : "Abrir painel"}
					title="Painel de trabalho"
				>
					<WorkspaceIcon name="panel" />
				</button>
				<div className="v2-header-more" ref={toolsRef}>
					<button
						type="button"
						className="v2-icon-btn v2-icon-only v2-header-more-trigger"
						ref={toolsTrigger}
						aria-label="Opções da conversa"
						title="Opções da conversa"
						aria-expanded={toolsOpen}
						aria-controls={toolsOpen ? toolsId : undefined}
						onClick={() => {
							setToolsOpen((v) => !v);
							setConfigOpen(false);
						}}
					>
						<WorkspaceIcon name="more" size={20} />
					</button>
					{toolsOpen && (
						<section
							id={toolsId}
							className="v2-header-more-panel"
							aria-label="Opções da conversa"
						>
							<div className="v2-popover-label">Conversa e execução</div>
							{onOpenIntegrations && (
								<button
									type="button"
									className="v2-btn"
									onClick={() => {
										setToolsOpen(false);
										onOpenIntegrations();
									}}
								>
									<WorkspaceIcon name="flow" size={16} /> Integrações Plugável
								</button>
							)}

							{bot && (
								<div className="v2-header-model" ref={configRef}>
									<button
										type="button"
										className="v2-icon-btn v2-model-trigger"
										aria-expanded={configOpen}
										aria-label="Configurar modelo e contexto"
										onClick={() => setConfigOpen((v) => !v)}
										title="Modelo e contexto"
									>
										<WorkspaceIcon name="sliders" size={16} />
										<span>
											{activeModel?.name ||
												(modelId
													? modelId.split("/").pop()
													: PROVIDER_LABELS[providerId] || providerId)}
										</span>
										<WorkspaceIcon name="chevron" size={14} />
									</button>
									{configOpen && (
										<div className="v2-header-popover">
											<div className="v2-popover-label">Modelo e execução</div>
											<label>
												Provedor
												<select
													className="v2-select"
													aria-label="Provedor"
													value={providerId}
													onChange={(e) => {
														const nextProv = e.target.value;
														const nextModels = providers.models[nextProv] || [];
														const nextAccts = providers.accounts.filter(
															(a) => a.provider_id === nextProv,
														);
														onChangeBotConfig({
															provider_id: nextProv,
															provider_account_id:
																nextAccts[0]?.id || "default",
															model_id: nextModels[0]?.id || "",
															reasoning_effort: "",
														});
													}}
												>
													{Object.entries(PROVIDER_LABELS).map(
														([id, label]) => (
															<option key={id} value={id}>
																{label}
															</option>
														),
													)}
												</select>
											</label>

											{accountsForProvider.length > 0 && (
												<label>
													Conta
													<select
														className="v2-select"
														aria-label="Conta"
														value={accountId}
														onChange={(e) =>
															onChangeBotConfig({
																provider_account_id: e.target.value,
															})
														}
													>
														{accountsForProvider.map((a) => (
															<option key={a.id} value={a.id}>
																{a.label || a.email || a.id}
															</option>
														))}
													</select>
												</label>
											)}

											<label>
												Modelo
												<select
													className="v2-select"
													aria-label="Modelo"
													value={modelId}
													onChange={(e) =>
														onChangeBotConfig({ model_id: e.target.value })
													}
												>
													<option value="">Modelo padrão</option>
													{modelsForProvider.map((m) => (
														<option key={m.id} value={m.id}>
															{m.name || m.id}
														</option>
													))}
												</select>
											</label>

											{(activeModel?.supports_effort ||
												providerId === "codex" ||
												providerId === "claude") && (
												<label>
													Raciocínio
													<select
														className="v2-select"
														aria-label="Esforço de raciocínio"
														value={effort}
														onChange={(e) =>
															onChangeBotConfig({
																reasoning_effort: e.target.value,
															})
														}
														style={{ maxWidth: 110 }}
													>
														<option value="">Esforço</option>
														{(
															activeModel?.efforts || ["low", "medium", "high"]
														).map((ef) => (
															<option key={ef} value={ef}>
																{ef}
															</option>
														))}
													</select>
												</label>
											)}
											<div className="v2-popover-divider" />
											<button
												type="button"
												className="v2-menu-action"
												onClick={() => {
													onEditBot(bot);
													setConfigOpen(false);
												}}
											>
												<WorkspaceIcon name="settings" size={16} />
												Editar agente
											</button>
											<button
												type="button"
												className="v2-menu-action"
												onClick={() => {
													onCompactContext();
													setConfigOpen(false);
												}}
											>
												<WorkspaceIcon name="memory" size={16} />
												Compactar contexto
											</button>
											<button
												type="button"
												className="v2-menu-action"
												onClick={() => {
													onResetContext();
													setConfigOpen(false);
												}}
											>
												<WorkspaceIcon name="threads" size={16} />
												Nova sessão de contexto
											</button>
										</div>
									)}
								</div>
							)}

							<label className="v2-conversation-field">
								<span>Conversa atual</span>
								<select
									className="v2-select"
									aria-label="Conversa"
									value={activeThreadId}
									onChange={(e) => onChangeThread(e.target.value)}
								>
									<option value="main">Conversa principal</option>
									{threads.map((t) => (
										<option key={t.id} value={t.id}>
											↳ {t.title}
										</option>
									))}
								</select>
							</label>
							{bot && (
								<button
									type="button"
									className="v2-menu-action v2-conversation-action"
									onClick={() => {
										setToolsOpen(false);
										onCreateThread();
									}}
									title="Nova conversa lateral"
									aria-label="Nova conversa lateral"
								>
									<WorkspaceIcon name="plus" size={18} />
									<span>Nova conversa</span>
								</button>
							)}

							<div className="v2-conversation-context">
								<span>Contexto utilizado</span>
								<ContextRing
									used={contextState?.context_used_tokens || 0}
									windowTokens={contextState?.context_window_tokens || 0}
								/>
							</div>

							<button
								type="button"
								className={`v2-menu-action v2-conversation-action ${pinnedOnly ? "is-selected" : ""}`}
								aria-pressed={pinnedOnly}
								onClick={() => {
									onTogglePinnedOnly();
									setToolsOpen(false);
									toolsTrigger.current?.focus();
								}}
								aria-label="Mensagens fixadas"
								title="Mensagens fixadas"
							>
								<WorkspaceIcon name="pin" size={18} />
								<span>
									{pinnedOnly
										? "Mostrar todas as mensagens"
										: "Mensagens fixadas"}
								</span>
							</button>
						</section>
					)}
				</div>
			</div>
			{(searchOpen || searchQuery) && (
				<div className="v2-chat-search">
					<WorkspaceIcon name="search" size={16} />
					<input
						autoFocus
						type="search"
						className="v2-search-input"
						aria-label="Buscar mensagens"
						placeholder="Buscar nesta conversa…"
						value={searchQuery}
						onChange={(e) => onSearchChange(e.target.value)}
						onKeyDown={(e) => {
							if (e.key === "Escape") {
								setSearchOpen(false);
								onSearchChange("");
							}
						}}
					/>
					<button
						type="button"
						className="v2-icon-btn v2-icon-only"
						aria-label="Fechar busca"
						onClick={() => {
							setSearchOpen(false);
							onSearchChange("");
						}}
					>
						<WorkspaceIcon name="close" size={16} />
					</button>
				</div>
			)}
		</header>
	);
}
