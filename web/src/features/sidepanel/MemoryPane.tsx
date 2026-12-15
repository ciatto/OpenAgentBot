import type { Bot, MemoryItem, Message } from "../../types";

export function MemoryPane({
	bot,
	memoryItems,
	pinnedMessages,
}: {
	bot?: Bot;
	memoryItems: MemoryItem[];
	pinnedMessages: Message[];
}) {
	const activeMemories = memoryItems.filter((m) => m.status !== "archived");
	const botMemories = bot
		? activeMemories.filter((m) => m.bot_id === bot.id)
		: [];
	const sharedMemories = activeMemories.filter((m) => !m.bot_id);

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
			{bot && (
				<div className="v2-card" style={{ padding: 12 }}>
					<strong style={{ fontSize: 13 }}>Memória Privada ({bot.name})</strong>
					<div
						style={{
							fontSize: 12.5,
							color: "var(--v2-text-soft)",
							whiteSpace: "pre-wrap",
						}}
					>
						{bot.memory?.trim() || "Nenhuma nota privada gravada ainda."}
					</div>
				</div>
			)}

			<div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
				<strong style={{ fontSize: 13 }}>
					Memórias de Trabalho ({botMemories.length})
				</strong>
				{botMemories.length === 0 ? (
					<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
						Decisões e aprendizados são extraídos automaticamente a cada ciclo
						de revisão.
					</div>
				) : (
					botMemories.map((item) => (
						<div
							key={item.id}
							className="v2-card"
							style={{ padding: 10, gap: 4 }}
						>
							<div
								style={{
									display: "flex",
									justifyContent: "space-between",
									gap: 6,
								}}
							>
								<strong style={{ fontSize: 12.5 }}>{item.title}</strong>
								<span className="v2-badge">{item.kind}</span>
							</div>
							<div
								style={{
									fontSize: 12,
									color: "var(--v2-text-soft)",
									whiteSpace: "pre-wrap",
								}}
							>
								{item.content}
							</div>
						</div>
					))
				)}
			</div>

			<section className="v2-memory-shared" aria-label="Memória compartilhada">
				<strong>Memória compartilhada ({sharedMemories.length})</strong>
				<p>Decisões e aprendizados disponíveis aos agentes deste workspace.</p>
				{sharedMemories.length === 0 ? (
					<p>Nenhum registro compartilhado.</p>
				) : (
					sharedMemories.map((item) => (
						<div className="v2-card" key={item.id}>
							<strong>{item.title}</strong>
							<span className="v2-badge">{item.kind}</span>
							<p className="v2-memory-content">{item.content}</p>
						</div>
					))
				)}
			</section>

			<div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
				<strong style={{ fontSize: 13 }}>
					Mensagens Fixadas ({pinnedMessages.length})
				</strong>
				{pinnedMessages.length === 0 ? (
					<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
						Nenhuma mensagem fixada neste canal.
					</div>
				) : (
					pinnedMessages.map((m) => (
						<div key={m.id} className="v2-card" style={{ padding: 10, gap: 4 }}>
							<strong style={{ fontSize: 12 }}>📌 {m.sender_name}</strong>
							<div style={{ fontSize: 12, color: "var(--v2-text-soft)" }}>
								{m.content.slice(0, 220)}
							</div>
						</div>
					))
				)}
			</div>
		</div>
	);
}
