import { useId, useRef, useState } from "react";
import type { ThemeMode } from "../themes/theme";
import { WorkspaceIcon, type WorkspaceIconName } from "./WorkspaceIcon";

export type WorkspaceView =
	| "chat"
	| "marketplace"
	| "providers"
	| "workflows"
	| "channels"
	| "crm"
	| "skills"
	| "runners"
	| "enterprise"
	| "settings";
export const WORKSPACE_NAV: Array<{
	id: WorkspaceView;
	icon: WorkspaceIconName;
	label: string;
	primary?: boolean;
}> = [
	{ id: "chat", icon: "chat", label: "Chats", primary: true },
	{ id: "workflows", icon: "flow", label: "Fluxos", primary: true },
	{ id: "marketplace", icon: "store", label: "Loja", primary: true },
	{ id: "providers", icon: "key", label: "Contas" },
	{ id: "channels", icon: "channel", label: "Canais" },
	{ id: "crm", icon: "users", label: "CRM" },
	{ id: "skills", icon: "skill", label: "Skills" },
	{ id: "runners", icon: "monitor", label: "Runners" },
	{ id: "enterprise", icon: "building", label: "Enterprise" },
	{ id: "settings", icon: "settings", label: "Ajustes", primary: true },
];

export function AppRail({
	activeView,
	onSelectView,
	onOpenCommandPalette,
	themeMode,
	onToggleTheme,
	runtimeMode,
}: {
	activeView: WorkspaceView;
	onSelectView: (view: WorkspaceView) => void;
	onOpenCommandPalette: () => void;
	themeMode: ThemeMode;
	onToggleTheme: () => void;
	runtimeMode: string;
}) {
	const [moreOpen, setMoreOpen] = useState(false);
	const activeSecondary = WORKSPACE_NAV.find(
		(item) => !item.primary && item.id === activeView,
	);
	const moreId = useId();
	const moreTrigger = useRef<HTMLButtonElement>(null);
	const closeMore = () => {
		setMoreOpen(false);
		moreTrigger.current?.focus();
	};
	const select = (view: WorkspaceView) => {
		setMoreOpen(false);
		onSelectView(view);
	};
	return (
		<aside className="v2-rail" aria-label="Navegação principal">
			<div className="v2-rail-logo" title="AgentBot" aria-label="AgentBot">
				A
			</div>
			<nav className="v2-rail-nav" aria-label="Workspace">
				{WORKSPACE_NAV.filter((item) => item.primary).map((item) => (
					<button
						key={item.id}
						type="button"
						className={`v2-rail-btn ${item.primary ? "v2-rail-primary" : "v2-rail-secondary"} ${activeView === item.id ? "is-active" : ""}`}
						aria-current={activeView === item.id ? "page" : undefined}
						onClick={() => select(item.id)}
						title={item.label}
						aria-label={item.label}
					>
						<WorkspaceIcon name={item.icon} />
						<span>{item.label}</span>
					</button>
				))}
			</nav>
			<div
				className="v2-mobile-more"
				onKeyDown={(e) => {
					if (e.key === "Escape" && moreOpen) closeMore();
				}}
			>
				<button
					type="button"
					className={`v2-rail-btn ${moreOpen || activeSecondary ? "is-active" : ""}`}
					aria-label={
						activeSecondary
							? "Mais opções — " + activeSecondary.label
							: "Mais opções"
					}
					title={activeSecondary?.label ?? "Mais opções"}
					aria-expanded={moreOpen}
					aria-controls={moreOpen ? moreId : undefined}
					ref={moreTrigger}
					onClick={() => setMoreOpen((v) => !v)}
				>
					<WorkspaceIcon name="more" />
					<span>Mais</span>
				</button>
				{moreOpen && (
					<>
						<button
							type="button"
							className="v2-mobile-more-scrim"
							aria-label="Fechar menu"
							onClick={closeMore}
						/>
						<nav
							id={moreId}
							className="v2-mobile-menu"
							aria-label="Mais ferramentas"
						>
							{WORKSPACE_NAV.filter((n) => !n.primary).map((n) => (
								<button
									key={n.id}
									type="button"
									aria-current={activeView === n.id ? "page" : undefined}
									onClick={() => {
										closeMore();
										select(n.id);
									}}
								>
									<WorkspaceIcon name={n.icon} />
									{n.label}
								</button>
							))}
							<button
								type="button"
								onClick={() => {
									setMoreOpen(false);
									onOpenCommandPalette();
								}}
							>
								<WorkspaceIcon name="search" />
								Buscar
							</button>
							<button
								type="button"
								onClick={() => {
									closeMore();
									onToggleTheme();
								}}
							>
								<WorkspaceIcon name={themeMode === "light" ? "sun" : "moon"} />
								Tema
							</button>
						</nav>
					</>
				)}
			</div>
			<div className="v2-rail-spacer" />
			<div className="v2-rail-utilities">
				<button
					type="button"
					className="v2-rail-btn"
					onClick={onOpenCommandPalette}
					title="Buscar (Cmd/Ctrl+K)"
					aria-label="Buscar"
				>
					<WorkspaceIcon name="search" />
					<span>Buscar</span>
				</button>
				<button
					type="button"
					className="v2-rail-btn"
					onClick={onToggleTheme}
					title="Alternar tema"
					aria-label="Alternar tema"
				>
					<WorkspaceIcon name={themeMode === "light" ? "sun" : "moon"} />
					<span>Tema</span>
				</button>
				<div className="v2-mode-chip" title={`Modo: ${runtimeMode || "local"}`}>
					<i />
					{runtimeMode || "local"}
				</div>
			</div>
		</aside>
	);
}
