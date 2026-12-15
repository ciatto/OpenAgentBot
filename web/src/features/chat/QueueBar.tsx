import type { QueueItem } from "../../types";

export function QueueBar({
	items,
	onAction,
	onDelete,
}: {
	items: QueueItem[];
	onAction: (id: string, action: "pause" | "resume" | "steer") => void;
	onDelete: (id: string) => void;
}) {
	if (!items || items.length === 0) return null;

	return (
		<div className="v2-queue-bar" aria-label="Fila de mensagens">
			<div
				style={{
					fontSize: 11,
					fontWeight: 700,
					color: "var(--v2-muted)",
					textTransform: "uppercase",
					letterSpacing: "0.06em",
				}}
			>
				Fila de envio ({items.length})
			</div>
			{items.map((item) => (
				<div key={item.id} className="v2-queue-item">
					<span>
						<strong
							className={`v2-badge ${item.status === "paused" ? "warn" : ""}`}
							style={{ marginRight: 6 }}
						>
							{item.status === "paused" ? "pausado" : "na fila"}
						</strong>
						{item.content}
					</span>
					<div style={{ display: "flex", gap: 4, flexShrink: 0 }}>
						<button
							type="button"
							className="v2-mini-btn"
							onClick={() => onAction(item.id, "steer")}
							title="Direcionar sessão em andamento"
						>
							Direcionar
						</button>
						{item.status === "paused" ? (
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => onAction(item.id, "resume")}
							>
								Retomar
							</button>
						) : (
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => onAction(item.id, "pause")}
							>
								Pausar
							</button>
						)}
						<button
							type="button"
							className="v2-mini-btn"
							onClick={() => onDelete(item.id)}
							title="Remover da fila"
						>
							×
						</button>
					</div>
				</div>
			))}
		</div>
	);
}
