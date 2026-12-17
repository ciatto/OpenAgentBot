import { openVoiceSession, voiceSessionAllowed, type VoiceSession } from "./features/voice/voice-session";
import { oauthReturnStatus } from "./sdk/plugavel";
import {
	lazy,
	Suspense,
	useCallback,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import {
	ApiError,
	apiUpload,
	approvalAction,
	archiveThread,
	cancelTask,
	compactBotContext,
	createBotThread,
	deleteFolder,
	deleteMessage,
	enqueueOrSteer,
	ensureLocalAuth,
	fetchMessages,
	fetchRunners,
	fetchWorkspace,
	markChannelRead,
	pinMessage,
	queueAction,
	reactMessage,
	removeQueueItem,
	resetBotContext,
	resolveDeepLink,
	saveBot,
	saveFolder,
	saveSkillFromMessage,
	saveWorkspaceSettings,
	sendMessage,
} from "./api";
import { CompanionProvider } from "./CompanionContext";
import { ChatHeader } from "./features/chat/ChatHeader";
import { Composer } from "./features/chat/Composer";
import { QueueBar } from "./features/chat/QueueBar";
import { applyDocumentLocale, t } from "./features/i18n/i18n";
import { AppRail, type WorkspaceView } from "./features/shell/AppRail";
import { Sidebar } from "./features/shell/Sidebar";
import { Mascot } from "./Mascot";
import type { SidePanelTab } from "./features/sidepanel/SidePanel";
import { applyTheme, resolveThemeMode } from "./features/themes/theme";
import { completedTeamWork, type TeamCompletion } from "./team-activity";
import type {
	AuthConfig,
	Bot,
	Message,
	RunnerNode,
	WorkspaceSnapshot,
} from "./types";

// Defer the marketplace and account integration controls until requested.
const UnifiedPlugavelPanel = lazy(() =>
	import("./features/integrations/UnifiedPlugavelPanel").then((module) => ({
		default: module.UnifiedPlugavelPanel,
	})),
);

// Message history (and rich cards) is unnecessary before a workspace is
// authenticated. Load it on demand; keep the composer in the initial shell.
const MessageList = lazy(() =>
	import("./features/chat/MessageList").then((module) => ({
		default: module.MessageList,
	})),
);

const BotCreatorModal = lazy(() =>
	import("./features/bots/BotCreatorModal").then((module) => ({
		default: module.BotCreatorModal,
	})),
);
const GroupCreatorModal = lazy(() =>
	import("./features/bots/BotCreatorModal").then((module) => ({
		default: module.GroupCreatorModal,
	})),
);
const CommandPalette = lazy(() =>
	import("./features/shell/CommandPalette").then((module) => ({
		default: module.CommandPalette,
	})),
);
const VoiceModal = lazy(() =>
	import("./features/voice/VoiceModal").then((module) => ({
		default: module.VoiceModal,
	})),
);
const SideAskDrawer = lazy(() =>
	import("./features/chat/SideAskDrawer").then((module) => ({
		default: module.SideAskDrawer,
	})),
);
const SidePanel = lazy(() =>
	import("./features/sidepanel/SidePanel").then((module) => ({
		default: module.SidePanel,
	})),
);
const SkillsPanel = lazy(() =>
	import("./SkillsPanel").then((module) => ({ default: module.SkillsPanel })),
);
const ChannelsPanel = lazy(() =>
	import("./features/channels/ChannelsPanel").then((module) => ({
		default: module.ChannelsPanel,
	})),
);
const CRMPanel = lazy(() =>
	import("./features/crm/CRMPanel").then((module) => ({
		default: module.CRMPanel,
	})),
);
const MarketplacePanel = lazy(() =>
	import("./features/marketplace/MarketplacePanel").then((module) => ({
		default: module.MarketplacePanel,
	})),
);
const ProvidersPanel = lazy(() =>
	import("./features/providers/ProvidersPanel").then((module) => ({
		default: module.ProvidersPanel,
	})),
);
const RunnersPanel = lazy(() =>
	import("./features/runners/RunnersPanel").then((module) => ({
		default: module.RunnersPanel,
	})),
);
const EnterpriseSaaSPanel = lazy(() =>
	import("./features/enterprise/EnterpriseSaaSPanel").then((module) => ({
		default: module.EnterpriseSaaSPanel,
	})),
);
const SettingsPanel = lazy(() =>
	import("./features/settings/SettingsPanel").then((module) => ({
		default: module.SettingsPanel,
	})),
);
const WorkflowsPanel = lazy(() =>
	import("./features/workflows/WorkflowsPanel").then((module) => ({
		default: module.WorkflowsPanel,
	})),
);

export default function App() {
	const [authConfig, setAuthConfig] = useState<AuthConfig | null>(null);
	const [authRequired, setAuthRequired] = useState(false);
	const [snapshot, setSnapshot] = useState<WorkspaceSnapshot | null>(null);
	const [runners, setRunners] = useState<RunnerNode[]>([]);
	const [activeView, setActiveView] = useState<WorkspaceView>("chat");
	const [chatIntegrationsOpen, setChatIntegrationsOpen] = useState(false);
	const [integrationReturn, setIntegrationReturn] =
		useState<ReturnType<typeof oauthReturnStatus>>(null);
	useEffect(() => {
		const url = new URL(window.location.href);
		const unified = url.searchParams.get("plugavel_unified");
		if (!url.searchParams.has("plugin_oauth") && unified === null) return;
		const result = unified === "failed"
			? { kind: "error" as const, message: t(document.documentElement.lang, "plugavel.error") }
			: oauthReturnStatus(url.searchParams.get("plugin_oauth"));
		url.searchParams.delete("plugin_oauth");
		url.searchParams.delete("plugavel_unified");
		window.history.replaceState(window.history.state, "", url.href);
		if (unified === "connected") setChatIntegrationsOpen(true);
		if (result) {
			setIntegrationReturn(result);
			setChatIntegrationsOpen(true);
		}
	}, []);

	const [deepLinkSlug, setDeepLinkSlug] = useState("");
	const [activeChannelId, setActiveChannelId] = useState("");
	const [activeThreadId, setActiveThreadId] = useState("main");
	const [messageState, setMessageState] = useState<{
		key: string;
		items: Message[];
		loaded: boolean;
	}>({ key: "", items: [], loaded: false });
	const [drafts, setDrafts] = useState<Record<string, string>>({});
	const [replies, setReplies] = useState<Record<string, Message | null>>({});
	const conversationKey = JSON.stringify([
		snapshot?.workspace_id || "",
		activeChannelId,
		activeThreadId || "main",
	]);
	const messages =
		messageState.key === conversationKey ? messageState.items : [];
	const messagesLoading =
		!!activeChannelId &&
		(messageState.key !== conversationKey || !messageState.loaded);
	const draftText = drafts[conversationKey] || "";
	const replyTo = replies[conversationKey] || null;
	const setDraftText = (text: string) =>
		setDrafts((prev) => ({ ...prev, [conversationKey]: text }));
	const setReplyTo = (message: Message | null) =>
		setReplies((prev) => ({ ...prev, [conversationKey]: message }));
	const conversationRef = useRef(conversationKey);
	conversationRef.current = conversationKey;
	const workspaceRef = useRef(snapshot?.workspace_id || "");
	workspaceRef.current = snapshot?.workspace_id || "";
	const messageRequest = useRef(0);
	const [searchQuery, setSearchQuery] = useState("");
	const [pinnedOnly, setPinnedOnly] = useState(false);
	const [sidePanelOpen, setSidePanelOpen] = useState(false);
	const [sidePanelTab, setSidePanelTab] = useState<SidePanelTab>("files");
	const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false);
	const [cmdkOpen, setCmdkOpen] = useState(false);
	const [botModalOpen, setBotModalOpen] = useState(false);
	const [editingBot, setEditingBot] = useState<Partial<Bot> | null>(null);
	const [groupModalOpen, setGroupModalOpen] = useState(false);
	const [teamCompletion, setTeamCompletion] = useState<TeamCompletion | null>(
		null,
	);
	const [voiceSession, setVoiceSession] = useState<VoiceSession | null>(null);
	const [sideAskOpen, setSideAskOpen] = useState(false);
	const [sideAskActivated, setSideAskActivated] = useState(false);
	const [errorBanner, setErrorBanner] = useState("");

	const prevTaskStates = useRef<Map<string, string>>(new Map());
	const refreshTimer = useRef<number | null>(null);
	const activeChannelRef = useRef(activeChannelId);
	const activeThreadRef = useRef(activeThreadId);
	activeChannelRef.current = activeChannelId;
	activeThreadRef.current = activeThreadId;

	const refreshWorkspace = useCallback(async () => {
		try {
			const ws = await fetchWorkspace();
			setSnapshot(ws);
			setAuthRequired(false);
			setErrorBanner("");
			applyTheme(ws.settings?.theme, ws.settings?.custom_theme_json);
			applyDocumentLocale(ws.settings?.locale);

			// Update default active channel if empty or no longer present.
			setActiveChannelId((prev) => {
				if (
					prev &&
					(ws.bots.some((b) => b.id === prev) ||
						ws.groups.some((g) => g.id === prev))
				) {
					return prev;
				}
				return ws.bots[0]?.id || ws.groups[0]?.id || "";
			});

			// Compute delegated team completion celebration safely.
			const botIDs = new Set(ws.bots.map((b) => b.id));
			const ch = activeChannelRef.current || ws.bots[0]?.id || "";
			if (ch) {
				const comp = completedTeamWork(
					ws.tasks,
					botIDs,
					ch,
					prevTaskStates.current,
				);
				if (comp) setTeamCompletion(comp);
			}
			const nextStates = new Map<string, string>();
			for (const t of ws.tasks) nextStates.set(t.id, t.status);
			prevTaskStates.current = nextStates;

			fetchRunners()
				.then((r) => setRunners(r.runners || []))
				.catch(() => {});
		} catch (e) {
			if (
				e instanceof ApiError &&
				(e.status === 401 || e.code === "UNAUTHORIZED")
			) {
				setAuthRequired(true);
			} else {
				setErrorBanner(
					e instanceof Error ? e.message : "Erro ao atualizar workspace.",
				);
			}
		}
	}, []);

	// Bootstrap auth + workspace on mount.
	useEffect(() => {
		let cancelled = false;
		(async () => {
			try {
				const cfg = await ensureLocalAuth();
				if (!cancelled) setAuthConfig(cfg);
			} catch {
				// Fallback: try workspace fetch directly to inspect auth state.
			}
			if (!cancelled) {
				await refreshWorkspace();
				if (typeof window !== "undefined") {
					const openMatch = /^\/open\/([^/]+)\/([^/?#]+)/.exec(
						window.location.pathname,
					);
					const qp = new URLSearchParams(window.location.search).get("open");
					const kind = openMatch?.[1] || (qp ? qp.split(":")[0] : "");
					const id =
						openMatch?.[2] ||
						(qp && qp.includes(":") ? qp.split(":").slice(1).join(":") : "");
					if (kind && id) {
						resolveDeepLink(kind, id)
							.then((res) => {
								setActiveView((res.target_view as WorkspaceView) || "chat");
								if (res.item?.slug) setDeepLinkSlug(res.item.slug);
								if (res.channel_id) setActiveChannelId(res.channel_id);
							})
							.catch(() => {});
					}
				}
			}
		})();
		return () => {
			cancelled = true;
		};
	}, [refreshWorkspace]);

	const loadMessagesForChannel = useCallback(
		async (channelId: string, threadId: string) => {
			if (!channelId) return;
			const key = JSON.stringify([
				workspaceRef.current,
				channelId,
				threadId || "main",
			]);
			if (key !== conversationRef.current) return;
			const request = ++messageRequest.current;
			try {
				const res = await fetchMessages(channelId, threadId);
				if (
					key !== conversationRef.current ||
					request !== messageRequest.current
				)
					return;
				setMessageState({
					key,
					items: (res.messages || []).filter(
						(m) =>
							m.channel_id === channelId &&
							(m.thread_id || "main") === (threadId || "main"),
					),
					loaded: true,
				});
				void markChannelRead(channelId).catch(() => {});
			} catch (e) {
				if (
					key !== conversationRef.current ||
					request !== messageRequest.current
				)
					return;
				setMessageState((prev) =>
					prev.key === key
						? { ...prev, loaded: true }
						: { key, items: [], loaded: true },
				);
				setErrorBanner(
					e instanceof Error ? e.message : "Erro ao carregar mensagens.",
				);
			}
		},
		[],
	);

	useEffect(() => {
		if (!snapshot || !activeChannelId) return;
		void loadMessagesForChannel(activeChannelId, activeThreadId);
	}, [
		snapshot?.workspace_id,
		activeChannelId,
		activeThreadId,
		loadMessagesForChannel,
	]);

	useEffect(() => {
		setSearchQuery("");
		setPinnedOnly(false);
		setSideAskOpen(false);
		setVoiceSession(current => current && !current.minimized ? {...current, minimized: true} : current);
	}, [conversationKey, activeView]);

	// Never carry audio or a pinned participant across an auth/workspace boundary.
	useEffect(() => {
		setVoiceSession(current => voiceSessionAllowed(current, snapshot?.workspace_id || "", snapshot?.bots.map(bot => bot.id) || [], authRequired) ? current : null);
	}, [snapshot, authRequired]);

	// Live SSE event stream.
	useEffect(() => {
		if (!snapshot?.workspace_id) return;
		const es = new EventSource(`/api/events?after=${snapshot.cursor || 0}`, {
			withCredentials: true,
		});

		const scheduleRefresh = () => {
			if (refreshTimer.current !== null) return;
			refreshTimer.current = window.setTimeout(() => {
				refreshTimer.current = null;
				void refreshWorkspace();
				if (activeChannelRef.current) {
					void loadMessagesForChannel(
						activeChannelRef.current,
						activeThreadRef.current,
					);
				}
			}, 180);
		};

		es.addEventListener("message", (ev) => {
			try {
				const msg = JSON.parse((ev as MessageEvent).data) as Message;
				const ch = activeChannelRef.current;
				const th = activeThreadRef.current || "main";
				if (msg.channel_id === ch && (msg.thread_id || "main") === th) {
					const key = conversationRef.current;
					setMessageState((prev) => {
						const items = prev.key === key ? prev.items : [];
						const idx = items.findIndex((x) => x.id === msg.id);
						const copy = [...items];
						if (idx >= 0) copy[idx] = msg;
						else copy.push(msg);
						return {
							key,
							items: copy,
							loaded: prev.key === key && prev.loaded,
						};
					});
					if (msg.role === "bot" && msg.status === "complete") {
						void markChannelRead(ch).catch(() => {});
					}
				}
				scheduleRefresh();
			} catch {
				scheduleRefresh();
			}
		});

		es.addEventListener("workspace", () => {
			scheduleRefresh();
		});

		return () => {
			es.close();
			if (refreshTimer.current !== null) {
				window.clearTimeout(refreshTimer.current);
				refreshTimer.current = null;
			}
		};
	}, [snapshot?.workspace_id, refreshWorkspace, loadMessagesForChannel]);

	// Cmd+K global shortcut.
	useEffect(() => {
		const onKeyDown = (e: KeyboardEvent) => {
			if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
				e.preventDefault();
				setCmdkOpen((v) => !v);
			}
		};
		window.addEventListener("keydown", onKeyDown);
		return () => window.removeEventListener("keydown", onKeyDown);
	}, []);

	const botsById = useMemo(() => {
		const map = new Map<string, Bot>();
		for (const b of snapshot?.bots || []) map.set(b.id, b);
		return map;
	}, [snapshot?.bots]);

	const activeBot = botsById.get(activeChannelId);
	const activeGroup = useMemo(
		() => (snapshot?.groups || []).find((g) => g.id === activeChannelId),
		[snapshot?.groups, activeChannelId],
	);

	const channelThreads = useMemo(() => {
		const targetBotId = activeBot?.id || "";
		return (snapshot?.threads || []).filter(
			(t) =>
				t.channel_id === activeChannelId ||
				(targetBotId && t.bot_id === targetBotId),
		);
	}, [snapshot?.threads, activeChannelId, activeBot?.id]);

	const channelQueue = useMemo(
		() =>
			(snapshot?.queue || []).filter(
				(q) =>
					q.channel_id === activeChannelId &&
					(q.thread_id || "main") === activeThreadId,
			),
		[snapshot?.queue, activeChannelId, activeThreadId],
	);

	const runningTask = useMemo(
		() =>
			(snapshot?.tasks || []).find(
				(t) =>
					t.channel_id === activeChannelId &&
					(t.status === "running" || t.status === "queued"),
			),
		[snapshot?.tasks, activeChannelId],
	);

	const activeContextState = useMemo(
		() =>
			(snapshot?.context_states || []).find(
				(c) =>
					c.channel_id === activeChannelId &&
					(c.thread_id || "main") === activeThreadId,
			),
		[snapshot?.context_states, activeChannelId, activeThreadId],
	);

	const toggleThemeQuick = async () => {
		if (!snapshot) return;
		const currentResolved = resolveThemeMode(snapshot.settings?.theme);
		const nextTheme = currentResolved === "dark" ? "light" : "dark";
		const nextSettings = {
			...snapshot.settings,
			theme: nextTheme,
			custom_theme_json: "",
		};
		applyTheme(nextTheme);
		setSnapshot((prev) => (prev ? { ...prev, settings: nextSettings } : prev));
		await saveWorkspaceSettings(nextSettings).catch(() => {});
	};

	if (authRequired) {
		return (
			<main
				style={{
					minHeight: "100dvh",
					display: "grid",
					placeItems: "center",
					padding: 24,
					background: "var(--v2-bg)",
					color: "var(--v2-text)",
				}}
			>
				<div
					className="v2-card"
					style={{
						width: "min(420px, 100%)",
						textAlign: "center",
						alignItems: "center",
						padding: 28,
					}}
				>
					<Mascot seed="ciatto" state="greeting" />
					<h1 style={{ margin: 0, fontSize: 24 }}>AgentBot</h1>
					<p style={{ margin: 0, color: "var(--v2-muted)", fontSize: 13 }}>
						{authConfig?.local_mode
							? "Conectando ao operador local..."
							: "Entre com sua Ciatto Account para acessar seu workspace e bots."}
					</p>
					{authConfig?.local_mode ? (
						<button
							type="button"
							className="v2-icon-btn primary"
							onClick={async () => {
								await ensureLocalAuth();
								await refreshWorkspace();
							}}
						>
							Entrar no Modo Local
						</button>
					) : (
						<a
							href="/api/auth/login"
							className="v2-icon-btn primary"
							style={{ textDecoration: "none" }}
						>
							Entrar com Ciatto Account
						</a>
					)}
				</div>
			</main>
		);
	}

	if (!snapshot) {
		return (
			<div
				style={{
					minHeight: "100dvh",
					display: "grid",
					placeItems: "center",
					background: "var(--v2-bg)",
					color: "var(--v2-text)",
				}}
			>
				<div
					style={{
						display: "flex",
						flexDirection: "column",
						alignItems: "center",
						gap: 12,
					}}
				>
					<Mascot seed="ciatto" state="thinking" />
					<div role="status" style={{ fontSize: 13, color: "var(--v2-muted)" }}>
						{errorBanner
							? "Não foi possível abrir o workspace."
							: "Carregando workspace…"}
					</div>
					{errorBanner && (
						<button
							type="button"
							className="v2-icon-btn primary"
							onClick={() => void refreshWorkspace()}
						>
							Tentar novamente
						</button>
					)}
					{errorBanner && <div className="v2-toast err">{errorBanner}</div>}
				</div>
			</div>
		);
	}

	const resolvedTheme = resolveThemeMode(snapshot.settings?.theme);

	return (
		<CompanionProvider
			catalog={snapshot.personalities || []}
			bots={snapshot.bots}
		>
			<div
				className={`v2-shell ${activeView !== "chat" ? "no-sidebar" : "chat-workspace"} ${mobileSidebarOpen ? "mobile-sidebar-open" : ""}`}
			>
				<AppRail
					activeView={activeView}
					onSelectView={(v) => {
						setActiveView(v);
						setMobileSidebarOpen(false);
					}}
					onOpenCommandPalette={() => setCmdkOpen(true)}
					themeMode={resolvedTheme}
					onToggleTheme={() => void toggleThemeQuick()}
					runtimeMode={snapshot.mode}
				/>

				{activeView === "chat" && mobileSidebarOpen && (
					<button
						type="button"
						className="v2-sidebar-scrim"
						tabIndex={-1}
						aria-label="Fechar menu de conversas"
						onClick={() => setMobileSidebarOpen(false)}
					/>
				)}
				{activeView === "chat" && (
					<Sidebar
						bots={snapshot.bots}
						groups={snapshot.groups}
						folders={snapshot.folders || []}
						unreadCounts={snapshot.unread_counts || {}}
						activeChannelId={activeChannelId}
						onSelectChannel={(ch) => {
							setActiveChannelId(ch);
							setActiveThreadId("main");
							setSearchQuery("");
							setPinnedOnly(false);
							setMobileSidebarOpen(false);
						}}
						onNewBot={() => {
							setEditingBot(null);
							setBotModalOpen(true);
						}}
						onEditBot={(bot) => {
							setEditingBot(bot);
							setBotModalOpen(true);
						}}
						onNewGroup={() => setGroupModalOpen(true)}
						onCreateFolder={async (name, color) => {
							await saveFolder({ name, color });
							await refreshWorkspace();
						}}
						onDeleteFolder={async (id) => {
							await deleteFolder(id);
							await refreshWorkspace();
						}}
						teamCompletion={teamCompletion}
						handoff={null}
						openOnMobile={mobileSidebarOpen}
						onCloseMobile={() => setMobileSidebarOpen(false)}
					/>
				)}

				<main className="v2-main">
					{errorBanner && (
						<div
							className="v2-toast err"
							style={{
								margin: 10,
								display: "flex",
								justifyContent: "space-between",
								alignItems: "center",
							}}
						>
							<span>{errorBanner}</span>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => setErrorBanner("")}
							>
								×
							</button>
						</div>
					)}

					{activeView === "chat" && (
						<>
							<ChatHeader
								bot={activeBot}
								group={activeGroup}
								providers={snapshot.providers}
								threads={channelThreads}
								activeThreadId={activeThreadId}
								contextState={activeContextState}
								pinnedOnly={pinnedOnly}
								searchQuery={searchQuery}
								sidePanelOpen={sidePanelOpen}
								conversationSidebarOpen={mobileSidebarOpen}
								onToggleMobileSidebar={() => setMobileSidebarOpen((v) => !v)}
								onChangeThread={(th) => setActiveThreadId(th)}
								onCreateThread={async () => {
									if (!activeBot) return;
									const title = window.prompt(
										"Título da nova conversa lateral:",
										"Investigação paralela",
									);
									if (!title?.trim()) return;
									const created = await createBotThread(
										activeBot.id,
										activeChannelId,
										title.trim(),
									);
									await refreshWorkspace();
									setActiveThreadId(created.id);
								}}
								onChangeBotConfig={async (patch) => {
									if (!activeBot) return;
									try {
										await saveBot({ ...activeBot, ...patch });
										await refreshWorkspace();
									} catch (e) {
										setErrorBanner(
											e instanceof Error
												? e.message
												: "Erro ao atualizar provedor/modelo.",
										);
									}
								}}
								onCompactContext={async () => {
									if (!activeBot) return;
									await compactBotContext(
										activeBot.id,
										activeChannelId,
										activeThreadId,
									);
									await Promise.all([
										refreshWorkspace(),
										loadMessagesForChannel(activeChannelId, activeThreadId),
									]);
								}}
								onResetContext={async () => {
									if (!activeBot) return;
									await resetBotContext(
										activeBot.id,
										activeChannelId,
										activeThreadId,
									);
									await Promise.all([
										refreshWorkspace(),
										loadMessagesForChannel(activeChannelId, activeThreadId),
									]);
								}}
								onSearchChange={setSearchQuery}
								onTogglePinnedOnly={() => setPinnedOnly((v) => !v)}
								onToggleSidePanel={() => setSidePanelOpen((v) => !v)}
								onOpenIntegrations={() => setChatIntegrationsOpen((v) => !v)}
								onEditBot={(bot) => {
									setEditingBot(bot);
									setBotModalOpen(true);
								}}
							/>

							<Suspense fallback={<div role="status" aria-live="polite" style={{ padding: 16 }}>Carregando conversa…</div>}>
								<MessageList
									key={conversationKey}
									loading={messagesLoading}
									messages={messages}
									botsById={botsById}
									activeBot={activeBot}
									pendingApprovals={snapshot.approvals || []}
									pinnedOnly={pinnedOnly}
									searchQuery={searchQuery}
									onUsePrompt={(txt) => setDraftText(txt)}
									onReact={async (id, emoji) => {
										await reactMessage(id, emoji);
										await loadMessagesForChannel(activeChannelId, activeThreadId);
									}}
									onPin={async (id, nextPinned) => {
										await pinMessage(id, nextPinned);
										await loadMessagesForChannel(activeChannelId, activeThreadId);
									}}
									onReply={(msg) => setReplyTo(msg)}
									onDelete={async (id) => {
										await deleteMessage(id);
										await loadMessagesForChannel(activeChannelId, activeThreadId);
									}}
									onSaveSkill={async (id) => {
										await saveSkillFromMessage(id);
										await refreshWorkspace();
									}}
									onApprovalAction={async (id, act) => {
										await approvalAction(id, act);
										await refreshWorkspace();
									}}
									onFork={async (msg) => {
										const res = await fetch(
											`/api/messages/${encodeURIComponent(msg.id)}/fork`,
											{
												method: "POST",
												credentials: "same-origin",
												headers: { "Content-Type": "application/json" },
												body: JSON.stringify({
													title: `Branch: ${msg.sender_name || "chat"}`,
												}),
											},
										);
										if (res.ok) {
											const data = (await res.json()) as {
												thread?: { id: string };
											};
											await refreshWorkspace();
											if (data.thread?.id) {
												setActiveThreadId(data.thread.id);
												await loadMessagesForChannel(
													activeChannelId,
													data.thread.id,
												);
											}
										}
									}}
								/>
							</Suspense>

							<div className="v2-composer-dock">
								<div className="v2-composer-inner">
									{chatIntegrationsOpen && (
										<section
											className="v2-chat-integrations"
											aria-label="Integrações na conversa"
										>
											<div className="v2-chat-integrations-heading">
												<strong>Integrações</strong>
												<button
													type="button"
													className="v2-btn"
													onClick={() => setChatIntegrationsOpen(false)}
												>
													Fechar
												</button>
											</div>
											{integrationReturn && (
												<div
													className="v2-plugavel-error"
													role={
														integrationReturn.kind === "error"
															? "alert"
															: "status"
													}
												>
													<p>{integrationReturn.message}</p>
													<button
														className="v2-mini-btn"
														type="button"
														onClick={() => setIntegrationReturn(null)}
													>
														Dispensar
													</button>
												</div>
											)}
											<Suspense fallback={<p role="status">Carregando integrações…</p>}>
												<UnifiedPlugavelPanel
													key={JSON.stringify([snapshot.workspace_id, activeBot?.id])}
													locale={snapshot.settings.locale}
													bot={activeBot ? { id: activeBot.id, name: activeBot.name } : undefined}
													onModelChange={refreshWorkspace}
												/>
											</Suspense>
										</section>
									)}
									{sideAskActivated && (
										<Suspense
											fallback={
												sideAskOpen ? (
													<div role="status">
														Carregando…{" "}
														<button
															type="button"
															onClick={() => setSideAskOpen(false)}
														>
															Fechar
														</button>
													</div>
												) : null
											}
										>
											<SideAskDrawer
												key={conversationKey}
												open={sideAskOpen}
												botId={activeBot?.id || activeChannelId}
												channelId={activeChannelId}
												threadId={activeThreadId}
												onUseAnswer={(answer) => setDraftText(draftText ? [draftText, answer].join("\n\n") : answer)}
												onClose={() => setSideAskOpen(false)}
											/>
										</Suspense>
									)}
									<QueueBar
										items={channelQueue}
										onAction={async (id, act) => {
											await queueAction(id, act);
											await refreshWorkspace();
										}}
										onDelete={async (id) => {
											await removeQueueItem(id);
											await refreshWorkspace();
										}}
									/>
									<Composer
										key={conversationKey}
										botId={activeBot?.id || activeChannelId}
										bots={snapshot.bots}
										isRunning={Boolean(runningTask)}
										replyTo={replyTo}
										draftText={draftText}
										onDraftChange={setDraftText}
										onClearReply={() => setReplyTo(null)}
										onUploadFile={async (bid, file) => apiUpload(bid, file)}
										onSend={async (content, attachments, replyToId) => {
											try {
												await sendMessage({
													channel_id: activeChannelId,
													thread_id: activeThreadId,
													content,
													attachments,
													reply_to_id: replyToId,
												});
												await Promise.all([
													refreshWorkspace(),
													loadMessagesForChannel(
														activeChannelId,
														activeThreadId,
													),
												]);
											} catch (e) {
												throw e;
											}
										}}
										onQueue={async (content, attachments) => {
											await enqueueOrSteer({
												channel_id: activeChannelId,
												thread_id: activeThreadId,
												bot_id: activeBot?.id || activeChannelId,
												content,
												attachments,
												mode: "queue",
											});
											await refreshWorkspace();
										}}
										onSteer={async (content) => {
											await enqueueOrSteer({
												channel_id: activeChannelId,
												thread_id: activeThreadId,
												bot_id: activeBot?.id || activeChannelId,
												content,
												mode: "steer",
											});
											await Promise.all([
												refreshWorkspace(),
												loadMessagesForChannel(activeChannelId, activeThreadId),
											]);
										}}
										onStop={async () => {
											if (!runningTask) return;
											await cancelTask(runningTask.id);
											await refreshWorkspace();
										}}
										onOpenVoice={() => {
											if (voiceSession) {
												setVoiceSession(current => current ? {...current, minimized: false} : null);
												return;
											}
											if (!activeBot) {
												setErrorBanner("Abra a conversa de um agente para iniciar uma chamada.");
												return;
											}
											setVoiceSession(current => openVoiceSession(current, {
												workspaceId: snapshot.workspace_id,
												botId: activeBot.id,
												botName: activeBot.name,
												locale: snapshot.settings?.locale || "pt-BR",
											}));
										}}
										onToggleSideAsk={() => {
											setSideAskActivated(true);
											setSideAskOpen((v) => !v);
										}}
									/>
								</div>
							</div>
						</>
					)}

					<Suspense
						fallback={
							<p role="status" className="v2-page">
								Carregando seção…
							</p>
						}
					>
						{activeView === "providers" && (
							<ProvidersPanel
								catalog={snapshot.providers}
								onRefresh={refreshWorkspace}
							/>
						)}

						{activeView === "workflows" && (
							<WorkflowsPanel bots={snapshot.bots} />
						)}

						{activeView === "marketplace" && (
							<MarketplacePanel
								bots={snapshot.bots}
								skills={snapshot.skills || []}
								initialSlug={deepLinkSlug}
								onInstalled={refreshWorkspace}
							/>
						)}

						{activeView === "channels" && (
							<ChannelsPanel bots={snapshot.bots} />
						)}

						{activeView === "crm" && <CRMPanel bots={snapshot.bots} />}

						{activeView === "skills" && (
							<div className="v2-page">
								<div className="v2-page-inner">
									<div>
										<h2 style={{ margin: 0 }}>Skills</h2>
										<p
											style={{
												margin: "4px 0 0",
												color: "var(--v2-muted)",
												fontSize: 13,
											}}
										>
											Importe SKILL.md, ative habilidades para seus bots ou
											transforme fluxos repetidos em skills permanentes.
										</p>
									</div>
									<div className="v2-card">
										<SkillsPanel
											skills={snapshot.skills || []}
											bots={snapshot.bots}
											onRefresh={refreshWorkspace}
										/>
									</div>
								</div>
							</div>
						)}

						{activeView === "runners" && (
							<RunnersPanel initialRunners={runners} />
						)}

						{activeView === "enterprise" && (
							<EnterpriseSaaSPanel bots={snapshot.bots} />
						)}

						{activeView === "settings" && (
							<SettingsPanel
								settings={snapshot.settings}
								providers={snapshot.providers}
								plugins={snapshot.plugins}
								workspaceID={snapshot.workspace_id}
								onSaved={(next) => {
									setSnapshot((prev) =>
										prev ? { ...prev, settings: next } : prev,
									);
								}}
							/>
						)}
					</Suspense>
				</main>

				{activeView === "chat" && sidePanelOpen && (
					<button
						type="button"
						className="v2-sidepanel-scrim"
						aria-label="Fechar painel de trabalho"
						onClick={() => setSidePanelOpen(false)}
					/>
				)}
				{activeView === "chat" && sidePanelOpen && (
					<Suspense
						fallback={
							<aside className="v2-sidepanel" aria-label="Painel de trabalho">
								<p role="status">Carregando painel…</p>
								<button type="button" onClick={() => setSidePanelOpen(false)}>
									Fechar
								</button>
							</aside>
						}
					>
						<SidePanel
							open={sidePanelOpen}
							activeTab={sidePanelTab}
							onSelectTab={setSidePanelTab}
							onClose={() => setSidePanelOpen(false)}
							bot={activeBot}
							channelId={activeChannelId}
							threads={channelThreads}
							activeThreadId={activeThreadId}
							memoryItems={snapshot.memory_items || []}
							messages={messages}
							hq={snapshot.hq}
							approvals={snapshot.approvals || []}
							usage={snapshot.usage || {}}
							onSelectThread={(th) => setActiveThreadId(th)}
							onCreateThread={async (bid, ch, title) => {
								const created = await createBotThread(bid, ch, title);
								await refreshWorkspace();
								setActiveThreadId(created.id);
							}}
							onArchiveThread={async (id) => {
								await archiveThread(id);
								if (activeThreadId === id) setActiveThreadId("main");
								await refreshWorkspace();
							}}
							onApprovalAction={async (id, act) => {
								await approvalAction(id, act);
								await refreshWorkspace();
							}}
						/>
					</Suspense>
				)}

				{botModalOpen && (
					<Suspense
						fallback={
							<div role="status">
								Carregando…{" "}
								<button type="button" onClick={() => setBotModalOpen(false)}>
									Fechar
								</button>
							</div>
						}
					>
						<BotCreatorModal
							key={editingBot?.id ?? "new"}
							open={botModalOpen}
							editingBot={editingBot}
							providers={snapshot.providers}
							folders={snapshot.folders || []}
							runners={runners}
							personalities={snapshot.personalities || []}
							onSaved={async (saved) => {
								await refreshWorkspace();
								setActiveView("chat");
								setActiveChannelId(saved.id);
								setActiveThreadId("main");
							}}
							onClose={() => setBotModalOpen(false)}
						/>
					</Suspense>
				)}

				{groupModalOpen && (
					<Suspense
						fallback={
							<div role="status">
								Carregando…{" "}
								<button type="button" onClick={() => setGroupModalOpen(false)}>
									Fechar
								</button>
							</div>
						}
					>
						<GroupCreatorModal
							open={groupModalOpen}
							bots={snapshot.bots}
							onSaved={async (grp) => {
								await refreshWorkspace();
								setActiveView("chat");
								setActiveChannelId(grp.id);
								setActiveThreadId("main");
							}}
							onClose={() => setGroupModalOpen(false)}
						/>
					</Suspense>
				)}

				{cmdkOpen && (
					<Suspense
						fallback={
							cmdkOpen ? (
								<div role="status">
									Carregando…{" "}
									<button type="button" onClick={() => setCmdkOpen(false)}>
										Fechar
									</button>
								</div>
							) : null
						}
					>
						<CommandPalette
							open={cmdkOpen}
							onClose={() => setCmdkOpen(false)}
							bots={snapshot.bots}
							groups={snapshot.groups}
							threads={snapshot.threads || []}
							onSelectChannel={(ch) => {
								setActiveView("chat");
								setMobileSidebarOpen(false);
								setActiveChannelId(ch);
								setActiveThreadId("main");
							}}
							onSelectThread={(ch, th) => {
								setActiveView("chat");
								setMobileSidebarOpen(false);
								setActiveChannelId(ch);
								setActiveThreadId(th);
							}}
							onSelectView={(v) => setActiveView(v)}
							extraActions={[
								{
									id: "act_new_bot",
									label: "Criar novo Bot (Prompt IA ou Manual)",
									hint: "Ação",
									run: () => {
										setEditingBot(null);
										setBotModalOpen(true);
									},
								},
								{
									id: "act_toggle_theme",
									label: "Alternar tema Claro / Escuro",
									hint: "Tema",
									run: () => void toggleThemeQuick(),
								},
							]}
						/>
					</Suspense>
				)}
				{voiceSessionAllowed(voiceSession, snapshot.workspace_id, snapshot.bots.map(bot => bot.id), authRequired) && (
					<Suspense fallback={<div className="v2-toast" role="status">Conectando chamada… <button type="button" onClick={() => setVoiceSession(null)}>Cancelar</button></div>}>
						<VoiceModal
							key={JSON.stringify([voiceSession.workspaceId, voiceSession.botId])}
							open
							botId={voiceSession.botId}
							botName={voiceSession.botName}
							locale={voiceSession.locale}
							minimized={voiceSession.minimized}
							onMinimize={() => setVoiceSession(current => current ? {...current, minimized: !current.minimized} : null)}
							onOpenChat={() => {
								setActiveView("chat");
								setMobileSidebarOpen(false);
								setActiveChannelId(voiceSession.botId);
								setActiveThreadId("main");
								setVoiceSession(current => current ? {...current, minimized: true} : null);
							}}
							onClose={() => setVoiceSession(null)}
						/>
					</Suspense>
				)}
			</div>
		</CompanionProvider>
	);
}
