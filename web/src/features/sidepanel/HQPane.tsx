import { ApprovalRequest } from "../../ApprovalRequest";
import { BotSchedules } from "../../BotSchedules";
import type { Approval, Bot, HQProjection, UsageSummary } from "../../types";

export function HQPane({
	bot,
	hq,
	approvals,
	usage,
	onApprovalAction,
	onOpenChat,
}: {
	bot?: Bot;
	hq?: HQProjection;
	approvals: Approval[];
	usage: UsageSummary;
	onApprovalAction: (id: string, action: "approve" | "deny") => Promise<void>;
	onOpenChat: () => void;
}) {
	const pending = approvals.filter((a) => a.status === "pending");

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 14 }}>
			{hq && (
				<div className="v2-card" style={{ padding: 12 }}>
					<strong style={{ fontSize: 13 }}>Status Operacional (HQ)</strong>
					<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
						<span className="v2-badge ok">
							Trabalhando: {hq.summary.working}
						</span>
						<span className="v2-badge">Na fila: {hq.summary.queued}</span>
						<span className="v2-badge warn">
							Aprovações: {hq.summary.waiting_approval}
						</span>
					</div>
					{typeof usage.total_cost_usd === "number" && (
						<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
							Custo acumulado: US$ {usage.total_cost_usd.toFixed(4)} ·{" "}
							{usage.runs || 0} execuções
						</div>
					)}
				</div>
			)}

			{pending.length > 0 && (
				<div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
					<strong style={{ fontSize: 13 }}>
						Aprovações Pendentes ({pending.length})
					</strong>
					{pending.map((app) => (
						<div key={app.id} className="v2-card" style={{ padding: 10 }}>
							<ApprovalRequest approval={app} />
							<div style={{ display: "flex", gap: 6 }}>
								<button
									type="button"
									className="v2-icon-btn primary"
									onClick={() => void onApprovalAction(app.id, "approve")}
								>
									Aprovar
								</button>
								<button
									type="button"
									className="v2-icon-btn danger"
									onClick={() => void onApprovalAction(app.id, "deny")}
								>
									Rejeitar
								</button>
							</div>
						</div>
					))}
				</div>
			)}

			{bot && (
				<div className="v2-card" style={{ padding: 12 }}>
					<strong style={{ fontSize: 13 }}>
						Rotinas & Agendamentos ({bot.name})
					</strong>
					<BotSchedules
						botID={bot.id}
						name={bot.name}
						onConversation={onOpenChat}
					/>
				</div>
			)}
		</div>
	);
}
