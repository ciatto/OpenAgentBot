import { extractNativeVisuals, NativeGenUI } from "./NativeGenUI";
import { toolDisplay } from "./tool-display";
import { useEffect, useId, useRef, useState } from "react";
import { ApprovalRequest } from "../../ApprovalRequest";
import { Mascot } from "../../Mascot";
import { RichMessage, safeLinkHref, timeLabel } from "../../primitives";
import type { Approval, Bot, Message, MessageArtifact } from "../../types";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { RichArtifactCard } from "./RichArtifactCard";

const QUICK_REACTIONS = ["👍", "✅", "🔥", "💡"];

export function MessageCard({
	message,
	bot,
	pendingApprovals,
	onReact,
	onPin,
	onReply,
	onDelete,
	onSaveSkill,
	onApprovalAction,
	onFork,
}: {
	message: Message;
	bot?: Bot;
	pendingApprovals?: Approval[];
	onReact?: (messageId: string, emoji: string) => void;
	onPin?: (messageId: string, nextPinned: boolean) => void;
	onReply?: (message: Message) => void;
	onDelete?: (messageId: string) => void;
	onSaveSkill?: (messageId: string) => void;
	onApprovalAction?: (approvalId: string, action: "approve" | "deny") => void;
	onFork?: (message: Message) => void;
}) {
	const [copied, setCopied] = useState(false);
	const [copyError, setCopyError] = useState(false);
	const [skillSaved, setSkillSaved] = useState(false);
	const [actionsOpen, setActionsOpen] = useState(false);
	const actionsId = useId();
	const actionsRef = useRef<HTMLDivElement>(null);
	const actionsTrigger = useRef<HTMLButtonElement>(null);
	const actionsPanel = useRef<HTMLDivElement>(null);
	useEffect(() => {
		const panel = actionsPanel.current;
		const trigger = actionsTrigger.current;
		if (
			!actionsOpen ||
			!panel ||
			!trigger ||
			typeof panel.showPopover !== "function"
		)
			return;
		panel.showPopover();
		const position = () => {
			const rect = trigger.getBoundingClientRect();
			const width = panel.offsetWidth;
			const height = panel.offsetHeight;
			panel.style.left =
				Math.max(
					8,
					Math.min(window.innerWidth - width - 8, rect.right - width),
				) + "px";
			panel.style.top =
				Math.max(
					8,
					Math.min(
						window.innerHeight - height - 8,
						rect.bottom + 6 <= window.innerHeight - height - 8
							? rect.bottom + 6
							: rect.top - height - 6,
					),
				) + "px";
		};
		position();
		window.addEventListener("resize", position);
		window.addEventListener("scroll", position, true);
		return () => {
			window.removeEventListener("resize", position);
			window.removeEventListener("scroll", position, true);
			if (panel.matches(":popover-open")) panel.hidePopover();
		};
	}, [actionsOpen]);
	useEffect(() => {
		if (!actionsOpen) return;
		const outside = (event: PointerEvent) => {
			if (!actionsRef.current?.contains(event.target as Node))
				setActionsOpen(false);
		};
		const escape = (event: KeyboardEvent) => {
			if (event.key === "Escape") {
				setActionsOpen(false);
				actionsTrigger.current?.focus();
			}
		};
		document.addEventListener("pointerdown", outside);
		document.addEventListener("keydown", escape);
		return () => {
			document.removeEventListener("pointerdown", outside);
			document.removeEventListener("keydown", escape);
		};
	}, [actionsOpen]);

	const isUser = message.role === "user";
	const isSystem = message.role === "system";
	const failover = message.metadata?.failover_from;
	const skillSuggestion = message.metadata?.skill_suggestion;
	const native =
		!isUser && message.status === "complete"
			? extractNativeVisuals(message.content || "")
			: {
					parts: message.content
						? [{ kind: "text" as const, text: message.content }]
						: [],
				};
	const matchedApprovals = (pendingApprovals || []).filter(
		(a) => a.status === "pending" && a.task_id && a.task_id === message.task_id,
	);
	const detectedArtifact: MessageArtifact | undefined =
		message.metadata?.artifact ||
		(() => {
			const htmlMatch = (message.content || "").match(
				/```artifact-html\s*\n([\s\S]*?)```/i,
			);
			if (htmlMatch)
				return {
					kind: "html",
					title: "Preview Interativo",
					content: htmlMatch[1],
				};
			const merMatch = (message.content || "").match(
				/```mermaid\s*\n([\s\S]*?)```/i,
			);
			if (merMatch)
				return {
					kind: "mermaid",
					title: "Diagrama Mermaid",
					content: merMatch[1],
				};
			return undefined;
		})();

	const handleCopy = async () => {
		try {
			if (!navigator.clipboard) throw new Error("Clipboard unavailable");
			await navigator.clipboard.writeText(message.content || "");
			setCopyError(false);
			setCopied(true);
			setTimeout(() => setCopied(false), 1600);
		} catch {
			setCopied(false);
			setCopyError(true);
		}
	};

	return (
		<article
			className={`v2-msg-row ${isUser ? "is-user" : ""} ${message.pinned ? "is-pinned" : ""} ${isSystem ? "cb-system-message" : ""}`}
			data-message-id={message.id}
		>
			<div className="v2-msg-card">
				<div
					className="v2-msg-head"
					style={{ justifyContent: isUser ? "flex-end" : "flex-start" }}
				>
					{!isUser && (
						<Mascot
							seed={message.sender_id || "ciatto"}
							compact
							trackAttention={false}
							state={message.status === "streaming" ? "speaking" : "idle"}
							personality={bot?.personality}
						/>
					)}
					<strong>{message.sender_name || (isUser ? "Você" : "Bot")}</strong>
					<time dateTime={message.at}>{timeLabel(message.at)}</time>
					{message.status === "streaming" && (
						<span className="v2-badge ok">gerando…</span>
					)}
					{message.status === "error" && (
						<span className="v2-badge err">falhou</span>
					)}
					{message.pinned && <span className="v2-badge warn">📌 fixada</span>}
					{failover && (
						<span
							className="v2-badge warn"
							title={`Failover automático de ${failover.provider_id} (${failover.reason || "cota/erro"})`}
						>
							Failover de {failover.provider_id}
						</span>
					)}
				</div>

				{message.thinking && (
					<details className="v2-thinking">
						<summary>Pensamento ({message.thinking.length} caracteres)</summary>
						<pre>{message.thinking}</pre>
					</details>
				)}

				{message.tool_calls && message.tool_calls.length > 0 && (
					<details className="v2-tools-summary">
						<summary>
							<WorkspaceIcon name="flow" size={15} /> Atividade da resposta{" "}
							<span>{message.tool_calls.length} registros</span>
						</summary>
						<div className="v2-tools-list">
							{message.tool_calls.map((tc) => (
								<details key={tc.id} className="v2-tool-card">
									<summary>
										<span className="v2-section-icon">
											<WorkspaceIcon name="flow" size={14} /> {tc.name}
										</span>
										<span
											className={`v2-badge ${tc.status === "error" ? "err" : tc.status === "completed" ? "ok" : ""}`}
										>
											{tc.status === "completed"
												? "Concluído"
												: tc.status === "error"
													? "Falhou"
													: tc.status === "running"
														? message.status === "complete"
															? "Estado não confirmado"
															: "Em execução"
														: tc.status}
										</span>
									</summary>
									{tc.arguments != null && (
										<pre>{toolDisplay(tc.arguments)}</pre>
									)}
									{tc.result != null && <pre>{toolDisplay(tc.result)}</pre>}
								</details>
							))}
						</div>
					</details>
				)}

				{native.parts.length ? (
					native.parts.map((part, i) =>
						part.kind === "text" ? (
							<div className="v2-msg-surface" key={i}>
								<RichMessage content={part.text} />
							</div>
						) : (
							<NativeGenUI key={i} visual={part.visual} />
						),
					)
				) : (
					<div className="v2-msg-surface">
						<span style={{ color: "var(--v2-muted)" }}>…</span>
					</div>
				)}
				{detectedArtifact && <RichArtifactCard artifact={detectedArtifact} />}

				{message.attachments && message.attachments.length > 0 && (
					<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
						{message.attachments.map((att, idx) => {
							const safeUrl =
								att.url && att.url.startsWith("/")
									? att.url
									: att.url
										? safeLinkHref(att.url)
										: null;
							return safeUrl ? (
								<a
									key={idx}
									href={safeUrl}
									target="_blank"
									rel="noopener noreferrer"
									className="v2-badge"
								>
									📎 {att.name}
								</a>
							) : (
								<span key={idx} className="v2-badge">
									📎 {att.name}
								</span>
							);
						})}
					</div>
				)}

				{matchedApprovals.map((app) => (
					<div key={app.id} className="v2-card" style={{ padding: 12 }}>
						<ApprovalRequest approval={app} />
						{onApprovalAction && (
							<div style={{ display: "flex", gap: 8 }}>
								<button
									type="button"
									className="v2-icon-btn primary"
									onClick={() => onApprovalAction(app.id, "approve")}
								>
									Aprovar ação
								</button>
								<button
									type="button"
									className="v2-icon-btn danger"
									onClick={() => onApprovalAction(app.id, "deny")}
								>
									Rejeitar
								</button>
							</div>
						)}
					</div>
				))}

				{skillSuggestion && (
					<div className="v2-skill-card">
						<div>
							<strong>💡 Sugestão de Skill: {skillSuggestion.name}</strong>
							<div style={{ color: "var(--v2-text-soft)" }}>
								{skillSuggestion.description}
							</div>
						</div>
						{onSaveSkill && (
							<button
								type="button"
								className="v2-icon-btn primary"
								disabled={skillSaved}
								onClick={() => {
									setSkillSaved(true);
									onSaveSkill(message.id);
								}}
							>
								{skillSaved ? "Skill salva!" : "Salvar Skill"}
							</button>
						)}
					</div>
				)}

				{message.reactions && message.reactions.length > 0 && (
					<div style={{ display: "flex", flexWrap: "wrap", gap: 4 }}>
						{message.reactions.map((r) => (
							<button
								key={r.emoji}
								type="button"
								className="v2-mini-btn"
								onClick={() => onReact?.(message.id, r.emoji)}
							>
								{r.emoji} {r.users.length}
							</button>
						))}
					</div>
				)}

				<div
					className="v2-msg-actions"
					style={{ justifyContent: isUser ? "flex-end" : "flex-start" }}
				>
					{onReply && (
						<button
							type="button"
							className="v2-mini-btn v2-message-action"
							onClick={() => onReply(message)}
							title="Responder"
							aria-label="Responder"
						>
							<WorkspaceIcon name="reply" size={15} />
						</button>
					)}
					<button
						type="button"
						className="v2-mini-btn v2-message-action"
						onClick={handleCopy}
						title={
							copied
								? "Copiado!"
								: copyError
									? "Não foi possível copiar. Tente novamente."
									: "Copiar"
						}
						aria-label={copied ? "Copiado!" : "Copiar"}
					>
						<WorkspaceIcon name={copied ? "check" : "copy"} size={15} />
					</button>
					{copyError && (
						<span
							role="status"
							style={{ fontSize: 11, color: "var(--v2-muted)" }}
						>
							Não foi possível copiar
						</span>
					)}

					<div className="v2-message-more" ref={actionsRef}>
						<button
							type="button"
							className="v2-mini-btn v2-message-action v2-message-more-trigger"
							aria-label="Mais ações da mensagem"
							title="Mais ações da mensagem"
							aria-expanded={actionsOpen}
							aria-controls={actionsOpen ? actionsId : undefined}
							ref={actionsTrigger}
							onClick={() => setActionsOpen((v) => !v)}
						>
							<WorkspaceIcon name="more" size={18} />
						</button>
						{actionsOpen && (
							<div
								id={actionsId}
								ref={actionsPanel}
								popover="manual"
								className="v2-message-more-panel"
								aria-label="Ações da mensagem"
							>
								{onReact && (
									<div className="v2-message-reaction-picker">
										{QUICK_REACTIONS.map((emoji) => (
											<button
												key={emoji}
												type="button"
												className="v2-mini-btn"
												aria-label={"Reagir " + emoji}
												onClick={() => {
													onReact(message.id, emoji);
													setActionsOpen(false);
													actionsTrigger.current?.focus();
												}}
											>
												{emoji}
											</button>
										))}
									</div>
								)}
								{onPin && (
									<button
										type="button"
										className="v2-mini-btn v2-message-action"
										onClick={() => {
											onPin(message.id, !message.pinned);
											setActionsOpen(false);
											actionsTrigger.current?.focus();
										}}
										title={message.pinned ? "Desafixar" : "Fixar"}
										aria-label={message.pinned ? "Desafixar" : "Fixar"}
									>
										<WorkspaceIcon name="pin" size={15} />
										<span>
											{message.pinned ? "Desafixar" : "Fixar mensagem"}
										</span>
									</button>
								)}
								{onFork && (
									<button
										type="button"
										className="v2-mini-btn v2-message-action"
										onClick={() => {
											onFork(message);
											setActionsOpen(false);
											actionsTrigger.current?.focus();
										}}
										title="Ramificar conversa a partir desta mensagem"
										aria-label="Ramificar conversa"
									>
										<WorkspaceIcon name="git" size={15} />
										<span>Ramificar conversa</span>
									</button>
								)}
								{onDelete && (
									<button
										type="button"
										className="v2-mini-btn v2-message-action v2-delete-action"
										onClick={() => {
											setActionsOpen(false);
											onDelete(message.id);
										}}
										aria-label="Excluir mensagem"
										title="Excluir mensagem"
									>
										<WorkspaceIcon name="trash" size={15} />
										<span>Excluir mensagem</span>
									</button>
								)}
							</div>
						)}
					</div>
				</div>
			</div>
		</article>
	);
}
