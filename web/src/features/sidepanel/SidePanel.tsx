import { Mascot } from "../../Mascot";
import type {
	Approval,
	Bot,
	BrowserScreenshot,
	BrowserStatus,
	ComputerScreenshot,
	ComputerStatus,
	FileContentResponse,
	FileEntry,
	GitDiffResponse,
	HQProjection,
	MemoryItem,
	Message,
	ThreadItem,
	UsageSummary,
	VaultCredential,
} from "../../types";
import { WorkspaceIcon, type WorkspaceIconName } from "../shell/WorkspaceIcon";
import { BrowserPane } from "./BrowserPane";
import { DesktopPane } from "./DesktopPane";
import { FilesPane } from "./FilesPane";
import { GitDiffPane } from "./GitDiffPane";
import { HQPane } from "./HQPane";
import { MemoryPane } from "./MemoryPane";
import { TablesPane } from "./TablesPane";
import { ThreadsPane } from "./ThreadsPane";

export type SidePanelTab =
	| "files"
	| "git"
	| "threads"
	| "memory"
	| "hq"
	| "tables"
	| "browser"
	| "desktop";

const TABS: Array<{
	id: SidePanelTab;
	label: string;
	icon: WorkspaceIconName;
}> = [
	{ id: "files", icon: "file", label: "Arquivos" },
	{ id: "git", icon: "git", label: "Git" },
	{ id: "threads", icon: "threads", label: "Threads" },
	{ id: "memory", icon: "memory", label: "Memória" },
	{ id: "hq", icon: "building", label: "HQ" },
	{ id: "tables", icon: "table", label: "Tabelas" },
	{ id: "browser", icon: "globe", label: "Browser" },
	{ id: "desktop", icon: "monitor", label: "Desktop" },
];

export function SidePanel({
	open,
	activeTab,
	onSelectTab,
	onClose,
	bot,
	channelId,
	threads,
	activeThreadId,
	memoryItems,
	messages,
	hq,
	approvals,
	usage,
	initialFiles,
	initialFilePreview,
	initialGitDiff,
	initialBrowserStatus,
	initialBrowserShot,
	initialCredentials,
	initialComputerStatus,
	initialComputerShot,
	onSelectThread,
	onCreateThread,
	onArchiveThread,
	onApprovalAction,
}: {
	open: boolean;
	activeTab: SidePanelTab;
	onSelectTab: (tab: SidePanelTab) => void;
	onClose: () => void;
	bot?: Bot;
	channelId: string;
	threads: ThreadItem[];
	activeThreadId: string;
	memoryItems: MemoryItem[];
	messages: Message[];
	hq?: HQProjection;
	approvals: Approval[];
	usage: UsageSummary;
	initialFiles?: FileEntry[];
	initialFilePreview?: FileContentResponse | null;
	initialGitDiff?: GitDiffResponse | null;
	initialBrowserStatus?: BrowserStatus | null;
	initialBrowserShot?: BrowserScreenshot | null;
	initialCredentials?: VaultCredential[];
	initialComputerStatus?: ComputerStatus | null;
	initialComputerShot?: ComputerScreenshot | null;
	onSelectThread: (threadId: string) => void;
	onCreateThread: (
		botId: string,
		channelId: string,
		title: string,
	) => Promise<void>;
	onArchiveThread: (threadId: string) => Promise<void>;
	onApprovalAction: (id: string, action: "approve" | "deny") => Promise<void>;
}) {
	if (!open) return null;

	const pinnedMessages = messages.filter((m) => m.pinned);

	return (
		<aside
			className="v2-sidepanel"
			aria-label="Painel de contexto e ferramentas"
		>
			<div className="v2-sidepanel-heading">
				<div>
					<span>Painel de trabalho</span>
					<strong>{TABS.find((tab) => tab.id === activeTab)?.label}</strong>
				</div>
				<button
					type="button"
					className="v2-icon-btn v2-icon-only"
					onClick={onClose}
					title="Fechar painel"
					aria-label="Fechar painel"
				>
					<WorkspaceIcon name="close" />
				</button>
			</div>
			{bot && (
				<div className="v2-sidepanel-agent">
					<Mascot
						seed={bot.id}
						personality={bot.personality}
						compact
						state={
							bot.presence === "thinking"
								? "thinking"
								: bot.presence === "working"
									? "working"
									: "idle"
						}
					/>
					<div className="v2-sidepanel-agent-text">
						<strong>{bot.name}</strong>
						<span>{bot.role || `@${bot.nickname}`}</span>
					</div>
				</div>
			)}
			<div className="v2-sidepanel-tabs" aria-label="Ferramentas do agente">
				{TABS.map((tab) => (
					<button
						key={tab.id}
						type="button"
						className={`v2-tab-btn ${activeTab === tab.id ? "is-active" : ""}`}
						onClick={() => onSelectTab(tab.id)}
						aria-label={tab.label}
						title={tab.label}
						aria-pressed={activeTab === tab.id}
					>
						<WorkspaceIcon name={tab.icon} size={18} />
						<span>{tab.label}</span>
					</button>
				))}
			</div>

			<div className="v2-sidepanel-body">
				{activeTab === "files" && bot && (
					<FilesPane
						botId={bot.id}
						initialEntries={initialFiles}
						initialPreview={initialFilePreview}
					/>
				)}
				{activeTab === "git" && bot && (
					<GitDiffPane botId={bot.id} initialData={initialGitDiff} />
				)}
				{activeTab === "threads" && bot && (
					<ThreadsPane
						botId={bot.id}
						channelId={channelId}
						threads={threads}
						activeThreadId={activeThreadId}
						onSelectThread={onSelectThread}
						onCreateThread={onCreateThread}
						onArchiveThread={onArchiveThread}
					/>
				)}
				{activeTab === "memory" && (
					<MemoryPane
						bot={bot}
						memoryItems={memoryItems}
						pinnedMessages={pinnedMessages}
					/>
				)}
				{activeTab === "hq" && (
					<HQPane
						bot={bot}
						hq={hq}
						approvals={approvals}
						usage={usage}
						onApprovalAction={onApprovalAction}
						onOpenChat={onClose}
					/>
				)}
				{activeTab === "tables" && <TablesPane />}
				{activeTab === "browser" && (
					<BrowserPane
						botId={bot?.id}
						initialStatus={initialBrowserStatus}
						initialScreenshot={initialBrowserShot}
						initialCredentials={initialCredentials}
					/>
				)}
				{activeTab === "desktop" && (
					<DesktopPane
						runnerId={bot?.runner_id || ""}
						initialStatus={initialComputerStatus}
						initialScreenshot={initialComputerShot}
					/>
				)}
				{!bot &&
					(activeTab === "files" ||
						activeTab === "git" ||
						activeTab === "threads") && (
						<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
							Selecione um bot individual para inspecionar seu diretório, Git ou
							threads.
						</div>
					)}
			</div>
		</aside>
	);
}
