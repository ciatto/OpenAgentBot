import { useMemo, useState } from "react";
import { saveBot } from "../../api";
import { Mascot } from "../../Mascot";
import type {
	BackupModel,
	Bot,
	FolderItem,
	PersonalityOption,
	ProviderCatalog,
	RunnerNode,
} from "../../types";

const PROVIDER_OPTIONS = [
	{ id: "codex", label: "Codex" },
	{ id: "claude", label: "Claude Code" },
	{ id: "antigravity", label: "Gemini (Antigravity CLI)" },
	{ id: "ciatto_ai", label: "Ciatto AI Gateway" },
	{ id: "openai_compat", label: "OpenAI / Local" },
	{ id: "custom_acp", label: "Custom ACP" },
];

export function BotEditor({
	initialBot,
	providers,
	folders,
	runners,
	personalities,
	onSaved,
	onCancel,
}: {
	initialBot?: Partial<Bot>;
	providers: ProviderCatalog;
	folders: FolderItem[];
	runners: RunnerNode[];
	personalities: PersonalityOption[];
	onSaved: (bot: Bot) => Promise<void> | void;
	onCancel: () => void;
}) {
	const [name, setName] = useState(initialBot?.name || "");
	const [nickname, setNickname] = useState(initialBot?.nickname || "");
	const [role, setRole] = useState(initialBot?.role || "");
	const [instructions, setInstructions] = useState(
		initialBot?.instructions || "",
	);
	const [memory, setMemory] = useState(initialBot?.memory || "");
	const [status, setStatus] = useState(initialBot?.status || "active");
	const [providerId, setProviderId] = useState(
		initialBot?.provider_id || "antigravity",
	);
	const [accountId, setAccountId] = useState(
		initialBot?.provider_account_id || "default",
	);
	const [modelId, setModelId] = useState(initialBot?.model_id || "");
	const [effort, setEffort] = useState(initialBot?.reasoning_effort || "");
	const [autonomy, setAutonomy] = useState(
		initialBot?.autonomy_mode || "autonomous",
	);
	const [workspaceDir, setWorkspaceDir] = useState(
		initialBot?.workspace_dir || "",
	);
	const [runnerId, setRunnerId] = useState(initialBot?.runner_id || "");
	const [folderId, setFolderId] = useState(initialBot?.folder_id || "");
	const [capsText, setCapsText] = useState(
		(initialBot?.capabilities || []).join(", "),
	);
	const [respText, setRespText] = useState(
		(initialBot?.responsibilities || []).join("\n"),
	);
	const [personality, setPersonality] = useState<string[]>(
		initialBot?.personality || ["pragmatico", "estrategico"],
	);
	const [backups, setBackups] = useState<BackupModel[]>(
		initialBot?.backup_models || [],
	);
	const [saving, setSaving] = useState(false);
	const [error, setError] = useState("");

	const accounts = useMemo(
		() => providers.accounts.filter((a) => a.provider_id === providerId),
		[providers.accounts, providerId],
	);
	const models = useMemo(
		() => providers.models[providerId] || [],
		[providers.models, providerId],
	);

	const toggleTrait = (id: string) => {
		setPersonality((prev) => {
			if (prev.includes(id)) return prev.filter((x) => x !== id);
			if (prev.length >= 3) return [...prev.slice(1), id];
			return [...prev, id];
		});
	};

	const addBackup = () => {
		if (backups.length >= 8) return;
		setBackups((prev) => [
			...prev,
			{ provider_id: "claude", account_id: "default", model_id: "" },
		]);
	};

	const handleSubmit = async (e: React.FormEvent) => {
		e.preventDefault();
		setSaving(true);
		setError("");
		try {
			const saved = await saveBot({
				id: initialBot?.id,
				revision: initialBot?.revision,
				name: name.trim(),
				nickname: nickname.trim().toLowerCase().replace(/^@+/, ""),
				role: role.trim(),
				instructions,
				memory,
				status,
				capabilities: capsText
					.split(",")
					.map((s) => s.trim())
					.filter(Boolean),
				responsibilities: respText
					.split("\n")
					.map((s) => s.trim())
					.filter(Boolean),
				personality,
				provider_id: providerId,
				provider_account_id: accountId || "default",
				model_id: modelId,
				reasoning_effort: effort,
				backup_models: backups.filter((b) => b.provider_id),
				autonomy_mode: autonomy,
				workspace_dir: workspaceDir.trim(),
				runner_id: runnerId,
				folder_id: folderId,
				avatar_color: initialBot?.avatar_color || "",
				hidden: initialBot?.hidden || false,
			});
			await onSaved(saved);
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao salvar bot.");
		} finally {
			setSaving(false);
		}
	};

	return (
		<form onSubmit={handleSubmit} className="v2-form-grid">
			{error && <div className="v2-toast err">{error}</div>}

			<div style={{ display: "flex", alignItems: "center", gap: 14 }}>
				<Mascot
					seed={initialBot?.id || nickname || "novo"}
					state="greeting"
					personality={personality}
				/>
				<div
					style={{
						flex: 1,
						display: "grid",
						gridTemplateColumns: "1fr 1fr",
						gap: 10,
					}}
				>
					<label>
						Nome
						<input
							className="v2-input"
							required
							value={name}
							onChange={(e) => setName(e.target.value)}
							placeholder="Engenheiro Sênior"
						/>
					</label>
					<label>
						Apelido (@menção)
						<input
							className="v2-input"
							required
							value={nickname}
							onChange={(e) => setNickname(e.target.value)}
							placeholder="engenheiro"
						/>
					</label>
				</div>
			</div>

			<div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 10 }}>
				<label>
					Função / Cargo
					<input
						className="v2-input"
						value={role}
						onChange={(e) => setRole(e.target.value)}
						placeholder="Arquiteto de Backend & DevOps"
					/>
				</label>
				<label>
					Autonomia
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={autonomy}
						onChange={(e) => setAutonomy(e.target.value)}
					>
						<option value="autonomous">
							Autônomo Total (sem confirmações)
						</option>
						<option value="supervised">Supervisionado</option>
						<option value="enterprise">
							Enterprise (aprovação em ações de risco)
						</option>
					</select>
				</label>
			</div>

			<div
				style={{ display: "grid", gridTemplateColumns: "1fr 1fr 1fr", gap: 10 }}
			>
				<label>
					Provedor
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={providerId}
						onChange={(e) => {
							const p = e.target.value;
							setProviderId(p);
							const firstModel = (providers.models[p] || [])[0]?.id || "";
							setModelId(firstModel);
						}}
					>
						{PROVIDER_OPTIONS.map((o) => (
							<option key={o.id} value={o.id}>
								{o.label}
							</option>
						))}
					</select>
				</label>
				<label>
					Conta
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={accountId}
						onChange={(e) => setAccountId(e.target.value)}
					>
						<option value="default">Padrão</option>
						{accounts
							.filter((a) => a.id !== "default")
							.map((a) => (
								<option key={a.id} value={a.id}>
									{a.label || a.id}
								</option>
							))}
					</select>
				</label>
				<label>
					Modelo
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={modelId}
						onChange={(e) => setModelId(e.target.value)}
					>
						<option value="">Padrão do provedor</option>
						{models.map((m) => (
							<option key={m.id} value={m.id}>
								{m.name || m.id}
							</option>
						))}
					</select>
				</label>
			</div>

			<div
				style={{ display: "grid", gridTemplateColumns: "1fr 1fr 1fr", gap: 10 }}
			>
				<label>
					Esforço (Effort)
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={effort}
						onChange={(e) => setEffort(e.target.value)}
					>
						<option value="">Padrão</option>
						<option value="low">low</option>
						<option value="medium">medium</option>
						<option value="high">high</option>
					</select>
				</label>
				<label>
					Pasta Lateral
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={folderId}
						onChange={(e) => setFolderId(e.target.value)}
					>
						<option value="">Sem pasta</option>
						{folders.map((f) => (
							<option key={f.id} value={f.id}>
								{f.name}
							</option>
						))}
					</select>
				</label>
				<label>
					Runner Remoto
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={runnerId}
						onChange={(e) => setRunnerId(e.target.value)}
					>
						<option value="">Local neste servidor</option>
						{runners.map((r) => (
							<option key={r.id} value={r.id}>
								{r.name} ({r.status})
							</option>
						))}
					</select>
				</label>
			</div>

			<div style={{ display: "grid", gridTemplateColumns: "2fr 1fr", gap: 10 }}>
				<label>
					Diretório de Trabalho (workspace_dir opcional)
					<input
						className="v2-input"
						value={workspaceDir}
						onChange={(e) => setWorkspaceDir(e.target.value)}
						placeholder="/caminho/do/projeto"
					/>
				</label>
				<label>
					Status
					<select
						className="v2-select"
						style={{ maxWidth: "100%" }}
						value={status}
						onChange={(e) => setStatus(e.target.value)}
					>
						<option value="active">Ativo</option>
						<option value="paused">Pausado</option>
					</select>
				</label>
			</div>

			<label>
				Instruções do Agente
				<textarea
					className="v2-textarea"
					rows={3}
					value={instructions}
					onChange={(e) => setInstructions(e.target.value)}
				/>
			</label>

			<div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 10 }}>
				<label>
					Competências (separadas por vírgula)
					<input
						className="v2-input"
						value={capsText}
						onChange={(e) => setCapsText(e.target.value)}
						placeholder="Go, React, PostgreSQL"
					/>
				</label>
				<label>
					Responsabilidades (uma por linha)
					<textarea
						className="v2-textarea"
						rows={2}
						value={respText}
						onChange={(e) => setRespText(e.target.value)}
					/>
				</label>
			</div>

			<label>
				Memória Privada Persistente
				<textarea
					className="v2-textarea"
					rows={2}
					value={memory}
					onChange={(e) => setMemory(e.target.value)}
				/>
			</label>

			<div className="v2-card" style={{ padding: 12 }}>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
					}}
				>
					<strong style={{ fontSize: 12.5 }}>
						Failover · Modelos de Backup ({backups.length}/8)
					</strong>
					<button
						type="button"
						className="v2-mini-btn"
						onClick={addBackup}
						disabled={backups.length >= 8}
					>
						+ Adicionar backup
					</button>
				</div>
				{backups.map((b, idx) => (
					<div
						key={idx}
						style={{
							display: "grid",
							gridTemplateColumns: "1fr 1fr 1fr auto",
							gap: 6,
						}}
					>
						<select
							className="v2-select"
							value={b.provider_id}
							onChange={(e) =>
								setBackups((prev) =>
									prev.map((x, i) =>
										i === idx ? { ...x, provider_id: e.target.value } : x,
									),
								)
							}
						>
							{PROVIDER_OPTIONS.map((o) => (
								<option key={o.id} value={o.id}>
									{o.label}
								</option>
							))}
						</select>
						<input
							className="v2-input"
							placeholder="account_id"
							value={b.account_id || ""}
							onChange={(e) =>
								setBackups((prev) =>
									prev.map((x, i) =>
										i === idx ? { ...x, account_id: e.target.value } : x,
									),
								)
							}
						/>
						<input
							className="v2-input"
							placeholder="model_id"
							value={b.model_id}
							onChange={(e) =>
								setBackups((prev) =>
									prev.map((x, i) =>
										i === idx ? { ...x, model_id: e.target.value } : x,
									),
								)
							}
						/>
						<button
							type="button"
							className="v2-mini-btn"
							onClick={() =>
								setBackups((prev) => prev.filter((_, i) => i !== idx))
							}
						>
							×
						</button>
					</div>
				))}
			</div>

			{personalities.length > 0 && (
				<div>
					<div
						style={{
							fontSize: 12,
							color: "var(--v2-text-soft)",
							marginBottom: 6,
						}}
					>
						Personalidade do Mascote (até 3)
					</div>
					<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
						{personalities.map((p) => {
							const selected = personality.includes(p.id);
							return (
								<button
									key={p.id}
									type="button"
									className={`v2-mini-btn ${selected ? "v2-badge ok" : ""}`}
									title={p.description}
									onClick={() => toggleTrait(p.id)}
								>
									{p.label}
								</button>
							);
						})}
					</div>
				</div>
			)}

			<div
				style={{
					display: "flex",
					justifyContent: "flex-end",
					gap: 8,
					paddingTop: 6,
				}}
			>
				<button type="button" className="v2-icon-btn" onClick={onCancel}>
					Cancelar
				</button>
				<button type="submit" className="v2-icon-btn primary" disabled={saving}>
					{saving
						? "Salvando…"
						: initialBot?.id
							? "Salvar Alterações"
							: "Criar Bot"}
				</button>
			</div>
		</form>
	);
}
