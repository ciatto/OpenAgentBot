import { useState } from "react";
import { generateBotProfile, saveGroup } from "../../api";
import type {
	Bot,
	FolderItem,
	Group,
	PersonalityOption,
	ProviderCatalog,
	RunnerNode,
} from "../../types";
import { BotEditor } from "./BotEditor";

export function BotCreatorModal({
	open,
	editingBot,
	providers,
	folders,
	runners,
	personalities,
	onSaved,
	onClose,
}: {
	open: boolean;
	editingBot?: Partial<Bot> | null;
	providers: ProviderCatalog;
	folders: FolderItem[];
	runners: RunnerNode[];
	personalities: PersonalityOption[];
	onSaved: (bot: Bot) => Promise<void> | void;
	onClose: () => void;
}) {
	const [mode, setMode] = useState<"prompt" | "manual">(
		editingBot?.id ? "manual" : "prompt",
	);
	const [promptText, setPromptText] = useState("");
	const [draft, setDraft] = useState<Partial<Bot> | undefined>(
		editingBot ?? undefined,
	);
	const [generating, setGenerating] = useState(false);
	const [error, setError] = useState("");

	if (!open) return null;

	const isEditing = Boolean(editingBot?.id);

	const handleGenerate = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!promptText.trim()) return;
		setGenerating(true);
		setError("");
		try {
			const generated = await generateBotProfile({ prompt: promptText.trim() });
			setDraft(generated);
			setMode("manual");
		} catch (err) {
			setError(
				err instanceof Error ? err.message : "Falha ao gerar perfil por IA.",
			);
		} finally {
			setGenerating(false);
		}
	};

	return (
		<div
			className="v2-modal-backdrop"
			onClick={onClose}
			role="dialog"
			aria-modal="true"
			aria-label={isEditing ? "Editar Bot" : "Criar Bot"}
		>
			<div className="v2-modal" onClick={(e) => e.stopPropagation()}>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
					}}
				>
					<h3 style={{ margin: 0 }}>
						{isEditing ? `Configurar ${editingBot?.name}` : "Novo Agente de IA"}
					</h3>
					<button type="button" className="v2-mini-btn" onClick={onClose}>
						×
					</button>
				</div>

				{!isEditing && (
					<div
						className="v2-tabs-row"
						style={{ gridTemplateColumns: "1fr 1fr" }}
					>
						<button
							type="button"
							className={`v2-tab-btn ${mode === "prompt" ? "is-active" : ""}`}
							onClick={() => setMode("prompt")}
						>
							✨ Criar por Prompt (IA)
						</button>
						<button
							type="button"
							className={`v2-tab-btn ${mode === "manual" ? "is-active" : ""}`}
							onClick={() => setMode("manual")}
						>
							⚙ Configuração Manual
						</button>
					</div>
				)}

				{error && <div className="v2-toast err">{error}</div>}

				{!isEditing && mode === "prompt" ? (
					<form onSubmit={handleGenerate} className="v2-form-grid">
						<label>
							Descreva o agente que você precisa
							<textarea
								className="v2-textarea"
								rows={4}
								required
								placeholder="Ex.: Um especialista sênior em Go e Postgres para revisar PRs, rodar testes e otimizar queries com autonomia total."
								value={promptText}
								onChange={(e) => setPromptText(e.target.value)}
							/>
						</label>
						<div
							style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}
						>
							<button type="button" className="v2-icon-btn" onClick={onClose}>
								Cancelar
							</button>
							<button
								type="submit"
								className="v2-icon-btn primary"
								disabled={generating || !promptText.trim()}
							>
								{generating ? "Gerando perfil…" : "✨ Gerar Perfil & Revisar"}
							</button>
						</div>
					</form>
				) : (
					<BotEditor
						key={draft?.nickname || editingBot?.id || "manual"}
						initialBot={draft ?? editingBot ?? undefined}
						providers={providers}
						folders={folders}
						runners={runners}
						personalities={personalities}
						onSaved={async (b) => {
							await onSaved(b);
							onClose();
						}}
						onCancel={onClose}
					/>
				)}
			</div>
		</div>
	);
}

export function GroupCreatorModal({
	open,
	bots,
	onSaved,
	onClose,
}: {
	open: boolean;
	bots: Bot[];
	onSaved: (group: Group) => Promise<void> | void;
	onClose: () => void;
}) {
	const [name, setName] = useState("");
	const [context, setContext] = useState("");
	const [selected, setSelected] = useState<string[]>([]);
	const [saving, setSaving] = useState(false);
	const [error, setError] = useState("");

	if (!open) return null;

	const toggleMember = (id: string) => {
		setSelected((prev) =>
			prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id],
		);
	};

	const handleSubmit = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!name.trim() || selected.length === 0) {
			setError("Informe o nome do grupo e selecione ao menos 1 bot.");
			return;
		}
		setSaving(true);
		setError("");
		try {
			const grp = await saveGroup({
				name: name.trim(),
				context,
				members: selected,
			});
			setName("");
			setContext("");
			setSelected([]);
			await onSaved(grp);
			onClose();
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao criar grupo.");
		} finally {
			setSaving(false);
		}
	};

	return (
		<div
			className="v2-modal-backdrop"
			onClick={onClose}
			role="dialog"
			aria-modal="true"
			aria-label="Criar Grupo"
		>
			<div
				className="v2-modal"
				onClick={(e) => e.stopPropagation()}
				style={{ width: "min(520px, 100%)" }}
			>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
					}}
				>
					<h3 style={{ margin: 0 }}>Novo Grupo / Equipe</h3>
					<button type="button" className="v2-mini-btn" onClick={onClose}>
						×
					</button>
				</div>
				{error && <div className="v2-toast err">{error}</div>}
				<form onSubmit={handleSubmit} className="v2-form-grid">
					<label>
						Nome da Equipe
						<input
							className="v2-input"
							required
							value={name}
							onChange={(e) => setName(e.target.value)}
							placeholder="Squad Produto"
						/>
					</label>
					<label>
						Contexto compartilhado
						<textarea
							className="v2-textarea"
							rows={3}
							value={context}
							onChange={(e) => setContext(e.target.value)}
							placeholder="Objetivos, repositório, padrões da equipe..."
						/>
					</label>
					<div>
						<div
							style={{
								fontSize: 12,
								color: "var(--v2-text-soft)",
								marginBottom: 6,
							}}
						>
							Participantes ({selected.length})
						</div>
						<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
							{bots
								.filter((b) => b.status === "active")
								.map((b) => (
									<button
										key={b.id}
										type="button"
										className={`v2-mini-btn ${selected.includes(b.id) ? "v2-badge ok" : ""}`}
										onClick={() => toggleMember(b.id)}
									>
										{b.name} (@{b.nickname})
									</button>
								))}
						</div>
					</div>
					<div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
						<button type="button" className="v2-icon-btn" onClick={onClose}>
							Cancelar
						</button>
						<button
							type="submit"
							className="v2-icon-btn primary"
							disabled={saving}
						>
							{saving ? "Criando…" : "Criar Grupo"}
						</button>
					</div>
				</form>
			</div>
		</div>
	);
}
