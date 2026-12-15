import { useEffect, useMemo, useRef, useState } from "react";
import type { Attachment, Bot, Message } from "../../types";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";

interface SpeechRecognitionLike {
	lang: string;
	interimResults: boolean;
	onresult:
		| ((e: { results: ArrayLike<ArrayLike<{ transcript: string }>> }) => void)
		| null;
	onend: (() => void) | null;
	onerror: (() => void) | null;
	start: () => void;
	stop: () => void;
}

export function Composer({
	botId,
	bots,
	isRunning,
	replyTo,
	draftText,
	onDraftChange,
	onClearReply,
	onUploadFile,
	onSend,
	onQueue,
	onSteer,
	onStop,
	onOpenVoice,
	onToggleSideAsk,
}: {
	botId: string;
	bots: Bot[];
	isRunning: boolean;
	replyTo: Message | null;
	draftText: string;
	onDraftChange: (v: string) => void;
	onClearReply: () => void;
	onUploadFile: (botId: string, file: File) => Promise<Attachment>;
	onSend: (
		text: string,
		attachments: Attachment[],
		replyToId?: string,
	) => Promise<void>;
	onQueue: (text: string, attachments: Attachment[]) => Promise<void>;
	onSteer: (text: string) => Promise<void>;
	onStop: () => Promise<void>;
	onOpenVoice?: () => void;
	onToggleSideAsk?: () => void;
}) {
	const [attachments, setAttachments] = useState<Attachment[]>([]);
	const [dragging, setDragging] = useState(false);
	const [uploading, setUploading] = useState(false);
	const [sending, setSending] = useState(false);
	const [listening, setListening] = useState(false);
	const [error, setError] = useState("");
	const sendingRef = useRef(false);
	const uploadingRef = useRef(false);
	const fileRef = useRef<HTMLInputElement>(null);
	const textareaRef = useRef<HTMLTextAreaElement>(null);
	useEffect(() => {
		const field = textareaRef.current;
		if (!field) return;
		field.style.height = "auto";
		field.style.height = Math.min(184, Math.max(32, field.scrollHeight)) + "px";
	}, [draftText]);
	const recRef = useRef<SpeechRecognitionLike | null>(null);

	const mentionMatch = useMemo(() => {
		const match = draftText.match(/(?:^|\s)@([a-z0-9_]*)$/i);
		if (!match) return null;
		const prefix = match[1].toLowerCase();
		return bots
			.filter(
				(b) =>
					b.status === "active" &&
					!b.hidden &&
					b.nickname.toLowerCase().startsWith(prefix),
			)
			.slice(0, 6);
	}, [draftText, bots]);

	useEffect(() => {
		return () => {
			recRef.current?.stop();
		};
	}, []);

	const speechSupported =
		typeof window !== "undefined" &&
		Boolean(
			(
				window as unknown as {
					SpeechRecognition?: unknown;
					webkitSpeechRecognition?: unknown;
				}
			).SpeechRecognition ||
				(window as unknown as { webkitSpeechRecognition?: unknown })
					.webkitSpeechRecognition,
		);

	const toggleVoice = () => {
		if (!speechSupported) return;
		if (listening) {
			recRef.current?.stop();
			setListening(false);
			return;
		}
		const Ctor =
			(
				window as unknown as {
					SpeechRecognition?: new () => SpeechRecognitionLike;
					webkitSpeechRecognition?: new () => SpeechRecognitionLike;
				}
			).SpeechRecognition ||
			(
				window as unknown as {
					webkitSpeechRecognition?: new () => SpeechRecognitionLike;
				}
			).webkitSpeechRecognition;
		if (!Ctor) return;
		const rec = new Ctor();
		rec.lang = "pt-BR";
		rec.interimResults = false;
		rec.onresult = (ev) => {
			const text = Array.from(ev.results)
				.map((r) => r[0]?.transcript || "")
				.join(" ")
				.trim();
			if (text) {
				onDraftChange(draftText ? `${draftText.trim()} ${text}` : text);
			}
		};
		rec.onend = () => setListening(false);
		rec.onerror = () => setListening(false);
		recRef.current = rec;
		setListening(true);
		rec.start();
	};

	const handleFiles = async (files: FileList | null) => {
		if (
			!files ||
			files.length === 0 ||
			!botId ||
			uploadingRef.current ||
			sendingRef.current
		)
			return;
		uploadingRef.current = true;
		setError("");
		setUploading(true);
		try {
			for (const file of Array.from(files)) {
				const uploaded = await onUploadFile(botId, file);
				setAttachments((prev) => [...prev, uploaded]);
			}
		} catch (e) {
			setError(e instanceof Error ? e.message : "Falha ao anexar arquivo.");
		} finally {
			uploadingRef.current = false;
			setUploading(false);
		}
	};

	const submitPrimary = async () => {
		const clean = draftText.trim();
		if (!clean || sendingRef.current || uploadingRef.current || !botId) return;
		sendingRef.current = true;
		setError("");
		setSending(true);
		try {
			if (isRunning) {
				await onQueue(clean, attachments);
			} else {
				await onSend(clean, attachments, replyTo?.id);
			}
			onDraftChange("");
			setAttachments([]);
			onClearReply();
		} catch (e) {
			setError(
				e instanceof Error
					? e.message
					: "Não foi possível enviar. Tente novamente.",
			);
		} finally {
			sendingRef.current = false;
			setSending(false);
		}
	};

	const submitSteer = async () => {
		if (attachments.length) {
			setError("Para enviar anexos, use a fila de mensagens.");
			return;
		}
		const clean = draftText.trim();
		if (!clean || sendingRef.current || uploadingRef.current || !botId) return;
		sendingRef.current = true;
		setError("");
		setSending(true);
		try {
			await onSteer(clean);
			onDraftChange("");
			setAttachments([]);
			onClearReply();
		} catch (e) {
			setError(
				e instanceof Error
					? e.message
					: "Não foi possível enviar. Tente novamente.",
			);
		} finally {
			sendingRef.current = false;
			setSending(false);
		}
	};

	const compact = !isRunning && !draftText && attachments.length === 0;
	const showSend = !onOpenVoice || !compact || sending || uploading;
	return (
		<div className="v2-composer-stack">
			{error && (
				<div role="alert" className="v2-composer-error">
					<span>{error}</span>
					<button
						type="button"
						className="v2-mini-btn"
						aria-label="Dispensar erro"
						onClick={() => setError("")}
					>
						×
					</button>
				</div>
			)}
			{replyTo && (
				<div
					className="v2-badge"
					style={{ justifyContent: "space-between", width: "100%" }}
				>
					<span>
						↩ Respondendo a {replyTo.sender_name}:{" "}
						{replyTo.content.slice(0, 70)}
					</span>
					<button type="button" className="v2-mini-btn" onClick={onClearReply}>
						×
					</button>
				</div>
			)}

			{mentionMatch && mentionMatch.length > 0 && (
				<div className="cb-mentions">
					{mentionMatch.map((m) => (
						<button
							key={m.id}
							type="button"
							onClick={() =>
								onDraftChange(
									draftText.replace(
										/(?:^|\s)@([a-z0-9_]*)$/i,
										(match) => `${match[0] === " " ? " " : ""}@${m.nickname} `,
									),
								)
							}
						>
							<strong>@{m.nickname}</strong>
							<small>
								{m.name} · {m.role}
							</small>
						</button>
					))}
				</div>
			)}

			<div
				className={`v2-composer-box ${compact ? "is-compact" : ""} ${dragging ? "is-drag" : ""}`}
				onDragOver={(e) => {
					e.preventDefault();
					setDragging(true);
				}}
				onDragLeave={() => setDragging(false)}
				onDrop={(e) => {
					e.preventDefault();
					setDragging(false);
					void handleFiles(e.dataTransfer.files);
				}}
			>
				{attachments.length > 0 && (
					<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
						{attachments.map((att, i) => (
							<span key={`${att.path}_${i}`} className="v2-badge ok">
								📎 {att.name}
								<button
									type="button"
									className="v2-mini-btn"
									style={{ border: 0, padding: "0 4px" }}
									onClick={() =>
										setAttachments((prev) => prev.filter((_, idx) => idx !== i))
									}
								>
									×
								</button>
							</span>
						))}
					</div>
				)}

				<textarea
					ref={textareaRef}
					aria-label="Mensagem para o agente"
					rows={1}
					placeholder={
						isRunning
							? "Adicione uma instrução à fila ou direcione o agente…"
							: "Mensagem…"
					}
					value={draftText}
					disabled={sending || !botId}
					onChange={(e) => onDraftChange(e.target.value)}
					onKeyDown={(e) => {
						if (
							e.key === "Enter" &&
							!e.shiftKey &&
							!e.nativeEvent.isComposing
						) {
							e.preventDefault();
							void submitPrimary();
						}
					}}
				/>

				<div className="v2-composer-toolbar">
					<div className="v2-composer-tools">
						<input
							ref={fileRef}
							type="file"
							multiple
							hidden
							onChange={(e) => {
								void handleFiles(e.target.files);
								e.target.value = "";
							}}
						/>
						<button
							type="button"
							className="v2-icon-btn v2-icon-only"
							onClick={() => fileRef.current?.click()}
							disabled={uploading || sending || !botId}
							aria-label="Anexar arquivos"
							title={uploading ? "Enviando…" : "Anexar arquivos"}
						>
							<WorkspaceIcon name="attach" />
						</button>
						{speechSupported && (
							<button
								type="button"
								className={`v2-icon-btn v2-icon-only ${listening ? "is-selected" : ""}`}
								aria-label="Ditado por voz"
								aria-pressed={listening}
								onClick={toggleVoice}
								title="Ditado por voz"
							>
								<WorkspaceIcon name="mic" />
							</button>
						)}

						{onToggleSideAsk && (
							<button
								type="button"
								className="v2-icon-btn v2-icon-only"
								onClick={onToggleSideAsk}
								title="Pergunta rápida paralela (Side-Ask)"
								aria-label="Pergunta paralela"
							>
								<WorkspaceIcon name="chat" />
							</button>
						)}
					</div>

					<div className="v2-composer-actions">
						{onOpenVoice && (
							<button
								type="button"
								className={`v2-icon-btn v2-icon-only v2-call-btn ${compact ? "primary" : ""}`}
								aria-label="Voz ao vivo"
								title="Iniciar chamada de voz"
								disabled={!botId || sending}
								onClick={onOpenVoice}
							>
								<WorkspaceIcon name="phone" size={19} />
							</button>
						)}

						{isRunning && (
							<>
								<button
									type="button"
									className="v2-icon-btn danger v2-icon-only"
									aria-label="Parar execução"
									title="Parar execução"
									onClick={() =>
										void onStop().catch((e) =>
											setError(
												e instanceof Error
													? e.message
													: "Falha ao interromper a execução.",
											),
										)
									}
								>
									<WorkspaceIcon name="stop" />
								</button>
								<button
									type="button"
									className="v2-icon-btn"
									onClick={() => void submitSteer()}
									disabled={!botId || !draftText.trim() || sending || uploading}
									title="Direcionar agora"
									aria-label="Direcionar agora"
								>
									<WorkspaceIcon name="bolt" size={15} />
									<span>Direcionar</span>
								</button>
							</>
						)}
						{showSend && (
							<button
								type="button"
								className="v2-icon-btn primary v2-send-btn"
								onClick={() => void submitPrimary()}
								disabled={!botId || !draftText.trim() || sending || uploading}
								title={isRunning ? "Adicionar à fila" : "Enviar mensagem"}
								aria-label={isRunning ? "Adicionar à fila" : "Enviar mensagem"}
							>
								<WorkspaceIcon name={isRunning ? "plus" : "arrowUp"} />
								{isRunning && <span>Fila</span>}
							</button>
						)}
					</div>
				</div>
			</div>
		</div>
	);
}
