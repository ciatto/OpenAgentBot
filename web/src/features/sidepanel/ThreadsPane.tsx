import { useState } from "react";
import type { ThreadItem } from "../../types";

export function ThreadsPane({
	botId,
	channelId,
	threads,
	activeThreadId,
	onSelectThread,
	onCreateThread,
	onArchiveThread,
}: {
	botId: string;
	channelId: string;
	threads: ThreadItem[];
	activeThreadId: string;
	onSelectThread: (threadId: string) => void;
	onCreateThread: (
		botId: string,
		channelId: string,
		title: string,
	) => Promise<void>;
	onArchiveThread: (threadId: string) => Promise<void>;
}) {
	const [title, setTitle] = useState("");
	const [busy, setBusy] = useState(false);

	const handleCreate = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!title.trim() || busy) return;
		setBusy(true);
		try {
			await onCreateThread(botId, channelId, title.trim());
			setTitle("");
		} finally {
			setBusy(false);
		}
	};

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
			<strong style={{ fontSize: 13 }}>Conversas Laterais (Threads)</strong>
			<form onSubmit={handleCreate} style={{ display: "flex", gap: 6 }}>
				<input
					className="v2-input"
					placeholder="Título da nova thread…"
					value={title}
					onChange={(e) => setTitle(e.target.value)}
				/>
				<button
					type="submit"
					className="v2-icon-btn primary"
					disabled={!title.trim() || busy}
				>
					+ Criar
				</button>
			</form>

			<div className="v2-file-list">
				<button
					type="button"
					className="v2-file-row"
					style={{
						borderColor:
							activeThreadId === "main" ? "var(--v2-accent)" : undefined,
					}}
					onClick={() => onSelectThread("main")}
				>
					<span>💬 Conversa Principal</span>
					<small className="v2-badge ok">principal</small>
				</button>
				{threads.map((t) => (
					<div
						key={t.id}
						style={{ display: "flex", gap: 4, alignItems: "center" }}
					>
						<button
							type="button"
							className="v2-file-row"
							style={{
								borderColor:
									activeThreadId === t.id ? "var(--v2-accent)" : undefined,
							}}
							onClick={() => onSelectThread(t.id)}
						>
							<span>↳ {t.title}</span>
						</button>
						<button
							type="button"
							className="v2-mini-btn"
							title="Arquivar thread"
							onClick={() => void onArchiveThread(t.id)}
						>
							✕
						</button>
					</div>
				))}
			</div>
		</div>
	);
}
