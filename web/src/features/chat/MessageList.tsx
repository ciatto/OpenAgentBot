import { RenderBoundary } from "../../RenderBoundary";
import type { ReactNode } from "react";
import {
	lazy,
	Suspense,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { Mascot } from "../../Mascot";
import type { Approval, Bot, Message } from "../../types";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";

const MessageCard = lazy(() =>
	import("./MessageCard").then((module) => ({ default: module.MessageCard })),
);

// Suspense may reveal messages after the parent's layout effect has run.
function MessageHistory({
	children,
	onReveal,
}: {
	children: ReactNode;
	onReveal: () => void;
}) {
	useLayoutEffect(() => {
		onReveal();
	}, [onReveal]);
	return <>{children}</>;
}

const STARTER_PROMPTS = [
	{
		icon: "search",
		title: "Analisar projeto",
		prompt:
			"Analise os arquivos atuais do workspace e me sugira melhorias prioritárias.",
	},
	{
		icon: "flow",
		title: "Planejar e executar",
		prompt:
			"Crie um plano prático com próximos passos e execute a primeira etapa com segurança.",
	},
	{
		icon: "threads",
		title: "Retomar trabalho",
		prompt:
			"Resuma o contexto recente deste projeto e liste pendências técnicas.",
	},
] as const;

export function MessageList({
	messages,
	loading = false,
	botsById,
	activeBot,
	pendingApprovals,
	pinnedOnly,
	searchQuery,
	onUsePrompt,
	onReact,
	onPin,
	onReply,
	onDelete,
	onSaveSkill,
	onApprovalAction,
	onFork,
}: {
	messages: Message[];
	loading?: boolean;
	botsById: Map<string, Bot>;
	activeBot?: Bot;
	pendingApprovals: Approval[];
	pinnedOnly: boolean;
	searchQuery: string;
	onUsePrompt: (text: string) => void;
	onReact: (messageId: string, emoji: string) => void;
	onPin: (messageId: string, pinned: boolean) => void;
	onReply: (msg: Message) => void;
	onDelete: (messageId: string) => void;
	onSaveSkill: (messageId: string) => void;
	onApprovalAction: (approvalId: string, action: "approve" | "deny") => void;
	onFork?: (msg: Message) => void;
}) {
	const [showQuiet, setShowQuiet] = useState(false);
	const feedRef = useRef<HTMLDivElement>(null);
	const followRef = useRef(true);
	const [showLatest, setShowLatest] = useState(false);
	const jumpToLatest = () => {
		const feed = feedRef.current;
		if (!feed) return;
		followRef.current = true;
		feed.scrollTop = feed.scrollHeight;
		setShowLatest(false);
	};
	const handleScroll = () => {
		const feed = feedRef.current;
		if (!feed) return;
		const atBottom =
			feed.scrollHeight - feed.scrollTop - feed.clientHeight <= 64;
		followRef.current = atBottom;
		setShowLatest(!atBottom);
	};

	const filtered = useMemo(() => {
		const q = searchQuery.trim().toLowerCase();
		return messages.filter((m) => {
			if (!showQuiet && m.quiet) return false;
			if (pinnedOnly && !m.pinned) return false;
			if (
				q &&
				!(m.content || "").toLowerCase().includes(q) &&
				!(m.sender_name || "").toLowerCase().includes(q)
			) {
				return false;
			}
			return true;
		});
	}, [messages, showQuiet, pinnedOnly, searchQuery]);

	const quietCount = useMemo(
		() => messages.filter((m) => m.quiet).length,
		[messages],
	);

	useLayoutEffect(() => {
		if (followRef.current) jumpToLatest();
	}, [filtered, loading]);

	return (
		<div
			className="v2-feed"
			ref={feedRef}
			onScroll={handleScroll}
			aria-busy={loading}
		>
			{quietCount > 0 && (
				<div
					style={{
						maxWidth: 860,
						margin: "0 auto 12px",
						display: "flex",
						justifyContent: "flex-end",
					}}
				>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={() => setShowQuiet((v) => !v)}
					>
						{showQuiet
							? "Ocultar logs silenciosos"
							: `Mostrar ${quietCount} atualizações silenciosas`}
					</button>
				</div>
			)}

			{loading && filtered.length === 0 ? (
				<div className="v2-chat-loading" role="status">
					<span className="v2-loading-dot" />
					Carregando conversa…
				</div>
			) : filtered.length === 0 ? (
				<div className="v2-empty-state">
					<Mascot
						seed={activeBot?.id || "ciatto"}
						state="greeting"
						personality={activeBot?.personality}
					/>
					<h2 className="v2-welcome-title">
						{activeBot ? "Como posso ajudar?" : "Escolha um canal"}
					</h2>
					<p className="v2-welcome-description">
						{pinnedOnly
							? "Nenhuma mensagem fixada nesta conversa."
							: searchQuery
								? "Nenhuma mensagem corresponde à busca."
								: activeBot
									? `Converse com ${activeBot.name} ou comece por uma sugestão.`
									: "Selecione um agente ou uma equipe para começar."}
					</p>
					{activeBot && !pinnedOnly && !searchQuery && (
						<div className="v2-prompts-grid">
							{STARTER_PROMPTS.map((prompt) => (
								<button
									key={prompt.title}
									type="button"
									className="v2-prompt-card"
									onClick={() => onUsePrompt(prompt.prompt)}
								>
									<WorkspaceIcon name={prompt.icon} size={20} />
									<span>{prompt.title}</span>
								</button>
							))}
						</div>
					)}
				</div>
			) : (
				<div className="v2-feed-inner">
					<Suspense
						fallback={
							<div role="status" className="v2-chat-loading">
								Carregando mensagens…
							</div>
						}
					>
						<MessageHistory
							onReveal={() => {
								if (followRef.current) jumpToLatest();
							}}
						>
							{filtered.map((msg) => (
								<RenderBoundary key={msg.id} compact>
									<MessageCard
										message={msg}
										bot={botsById.get(msg.sender_id) || activeBot}
										pendingApprovals={pendingApprovals}
										onReact={onReact}
										onPin={onPin}
										onReply={onReply}
										onDelete={onDelete}
										onSaveSkill={onSaveSkill}
										onApprovalAction={onApprovalAction}
										onFork={onFork}
									/>
								</RenderBoundary>
							))}
						</MessageHistory>
					</Suspense>
				</div>
			)}
			{showLatest && filtered.length > 0 && (
				<div className="v2-latest-wrap">
					<button
						type="button"
						className="v2-icon-btn v2-latest-button"
						onClick={jumpToLatest}
					>
						<WorkspaceIcon name="chevron" size={16} />
						Ir para mensagens recentes
					</button>
				</div>
			)}
		</div>
	);
}
