import { useEffect, useMemo, useState } from "react";
import type { Bot, Group, ThreadItem } from "../../types";
import type { WorkspaceView } from "./AppRail";

export interface CommandPaletteAction {
	id: string;
	label: string;
	hint?: string;
	run: () => void;
}

export function CommandPalette({
	open,
	onClose,
	bots,
	groups,
	threads,
	onSelectChannel,
	onSelectThread,
	onSelectView,
	extraActions,
}: {
	open: boolean;
	onClose: () => void;
	bots: Bot[];
	groups: Group[];
	threads: ThreadItem[];
	onSelectChannel: (id: string) => void;
	onSelectThread: (channelId: string, threadId: string) => void;
	onSelectView: (view: WorkspaceView) => void;
	extraActions: CommandPaletteAction[];
}) {
	const [query, setQuery] = useState("");

	useEffect(() => {
		if (!open) setQuery("");
	}, [open]);

	const items = useMemo<CommandPaletteAction[]>(() => {
		const all: CommandPaletteAction[] = [
			...bots.map((b) => ({
				id: `bot_${b.id}`,
				label: `Abrir chat com ${b.name} (@${b.nickname})`,
				hint: b.provider_id || "ciatto_ai",
				run: () => {
					onSelectView("chat");
					onSelectChannel(b.id);
				},
			})),
			...groups.map((g) => ({
				id: `grp_${g.id}`,
				label: `Abrir grupo ${g.name}`,
				hint: `${g.members.length} bots`,
				run: () => {
					onSelectView("chat");
					onSelectChannel(g.id);
				},
			})),
			...threads.map((t) => ({
				id: `thr_${t.id}`,
				label: `Thread: ${t.title}`,
				hint: t.channel_id,
				run: () => {
					onSelectView("chat");
					onSelectThread(t.channel_id, t.id);
				},
			})),
			{
				id: "nav_marketplace",
				label: "Marketplace · Apps MCP, Templates, Skills & Grok ZIP",
				hint: "Loja",
				run: () => onSelectView("marketplace"),
			},
			{
				id: "nav_providers",
				label: "Gerenciar Contas & Provedores (Codex, Claude, Antigravity)",
				hint: "Contas",
				run: () => onSelectView("providers"),
			},
			{
				id: "nav_workflows",
				label: "Workflows Visuais DAG & Automações (.ics)",
				hint: "Fluxos",
				run: () => onSelectView("workflows"),
			},
			{
				id: "nav_channels",
				label: "Canais Externos (WhatsApp, Telegram, Discord, Slack)",
				hint: "Canais",
				run: () => onSelectView("channels"),
			},
			{
				id: "nav_crm",
				label: "CRM · Contatos, Funil & Histórico",
				hint: "CRM",
				run: () => onSelectView("crm"),
			},
			{
				id: "nav_skills",
				label: "Explorar e Importar Skills",
				hint: "Skills",
				run: () => onSelectView("skills"),
			},
			{
				id: "nav_runners",
				label: "Runners Remotos & Pareamento",
				hint: "Runners",
				run: () => onSelectView("runners"),
			},
			{
				id: "nav_enterprise",
				label: "Enterprise · SaaS, Créditos, Smart Router & RAG",
				hint: "Enterprise",
				run: () => onSelectView("enterprise"),
			},
			{
				id: "nav_settings",
				label: "Configurações de Workspace, Autonomia & Temas",
				hint: "Ajustes",
				run: () => onSelectView("settings"),
			},
			...extraActions,
		];
		const q = query.trim().toLowerCase();
		if (!q) return all.slice(0, 14);
		return all
			.filter(
				(item) =>
					item.label.toLowerCase().includes(q) ||
					(item.hint || "").toLowerCase().includes(q),
			)
			.slice(0, 16);
	}, [
		bots,
		groups,
		threads,
		extraActions,
		query,
		onSelectChannel,
		onSelectThread,
		onSelectView,
	]);

	if (!open) return null;

	return (
		<div
			className="v2-modal-backdrop"
			onClick={onClose}
			role="dialog"
			aria-modal="true"
			aria-label="Paleta de comandos"
		>
			<div className="v2-cmdk" onClick={(e) => e.stopPropagation()}>
				<div
					style={{ padding: 12, borderBottom: "1px solid var(--v2-border)" }}
				>
					<input
						autoFocus
						type="search"
						className="v2-search-input"
						placeholder="Ir para bot, thread, provedor ou ação..."
						value={query}
						onChange={(e) => setQuery(e.target.value)}
						onKeyDown={(e) => {
							if (e.key === "Escape") onClose();
							if (e.key === "Enter" && items[0]) {
								items[0].run();
								onClose();
							}
						}}
					/>
				</div>
				<div className="v2-cmdk-list">
					{items.length === 0 ? (
						<div
							style={{ padding: 16, fontSize: 13, color: "var(--v2-muted)" }}
						>
							Nenhum resultado encontrado.
						</div>
					) : (
						items.map((item) => (
							<button
								key={item.id}
								type="button"
								className="v2-cmdk-item"
								onClick={() => {
									item.run();
									onClose();
								}}
							>
								<span>{item.label}</span>
								{item.hint ? (
									<span className="v2-badge">{item.hint}</span>
								) : null}
							</button>
						))
					)}
				</div>
			</div>
		</div>
	);
}
