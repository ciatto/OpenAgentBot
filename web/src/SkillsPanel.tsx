import { useState } from "react";
import { listSkillRevisions, restoreSkillRevision, reviseSkill } from "./api";
import type { SkillRevision } from "./types";

type Skill = {
	id: string;
	bot_id: string;
	name: string;
	description: string;
	procedure?: string;
	source_kind?: string;
	source_ref?: string;
	source_version?: string;
	format_version?: string;
	license?: string;
	compatibility?: string;
	trust_level?: string;
	enabled?: boolean;
	usage_count: number;
};
type Bot = { id: string; name: string; nickname: string };

async function request<T>(url: string, body?: unknown): Promise<T> {
	const response = await fetch(url, {
		method: body === undefined ? "GET" : "POST",
		credentials: "same-origin",
		cache: "no-store",
		headers: body === undefined ? {} : { "Content-Type": "application/json" },
		body: body === undefined ? undefined : JSON.stringify(body),
	});
	const data = await response.json().catch(() => null);
	if (!response.ok)
		throw new Error(data?.error?.message || "Não foi possível concluir agora.");
	return data as T;
}

export function SkillsPanel({
	skills,
	bots,
	onRefresh,
}: {
	skills: Skill[];
	bots: Bot[];
	onRefresh: () => Promise<void>;
}) {
	const [skillMD, setSkillMD] = useState("");
	const [sourceRef, setSourceRef] = useState("");
	const [botID, setBotID] = useState("");
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState("");
	const [revisionsFor, setRevisionsFor] = useState<string>("");
	const [revisions, setRevisions] = useState<SkillRevision[]>([]);
	const [editingProc, setEditingProc] = useState<string>("");
	const [editingDesc, setEditingDesc] = useState<string>("");

	const run = async (fn: () => Promise<void>) => {
		setBusy(true);
		setError("");
		try {
			await fn();
		} catch (e) {
			setError(
				e instanceof Error ? e.message : "Não foi possível concluir agora.",
			);
		} finally {
			setBusy(false);
		}
	};
	const importSkill = () =>
		run(async () => {
			if (!skillMD.trim()) throw new Error("Selecione ou cole um SKILL.md.");
			await request("/api/skills/import", {
				skill_md: skillMD,
				source_ref: sourceRef.trim(),
				source_kind: "community",
				trust_level: "community",
				bot_id: botID,
			});
			setSkillMD("");
			setSourceRef("");
			await onRefresh();
		});
	const toggle = (skill: Skill) =>
		run(async () => {
			await request(
				`/api/skills/${skill.id}/${skill.enabled === false ? "enable" : "disable"}`,
				{},
			);
			await onRefresh();
		});

	const openRevisions = (skill: Skill) =>
		run(async () => {
			if (revisionsFor === skill.id) {
				setRevisionsFor("");
				return;
			}
			const res = await listSkillRevisions(skill.id);
			setRevisions(res.revisions || []);
			setEditingDesc(skill.description || "");
			setEditingProc(res.revisions?.[0]?.procedure || skill.procedure || "");
			setRevisionsFor(skill.id);
		});

	const saveNewRevision = (skillId: string) =>
		run(async () => {
			await reviseSkill(skillId, editingDesc, editingProc);
			const res = await listSkillRevisions(skillId);
			setRevisions(res.revisions || []);
			await onRefresh();
		});

	const restoreRevision = (skillId: string, rev: number) =>
		run(async () => {
			await restoreSkillRevision(skillId, rev);
			const res = await listSkillRevisions(skillId);
			setRevisions(res.revisions || []);
			setEditingProc(res.revisions?.[0]?.procedure || "");
			await onRefresh();
		});

	return (
		<div className="cb-skills-panel">
			<p className="cb-hint">
				Importe instruções especializadas para seus agentes. As revisões são
				preservadas.
			</p>
			{error ? (
				<div className="cb-error" role="alert">
					{error}
				</div>
			) : null}
			<form
				onSubmit={(e) => {
					e.preventDefault();
					void importSkill();
				}}
			>
				<label>
					Arquivo SKILL.md
					<input
						type="file"
						className="v2-file-input"
						accept=".md,text/markdown,text/plain"
						onChange={(e) => {
							const file = e.target.files?.[0];
							if (!file) return;
							void file
								.text()
								.then(setSkillMD)
								.catch(() => setError("Não foi possível ler o arquivo."));
						}}
					/>
				</label>
				<label>
					Ou cole o SKILL.md
					<textarea
						className="v2-textarea"
						rows={5}
						maxLength={128000}
						value={skillMD}
						onChange={(e) => setSkillMD(e.target.value)}
						placeholder={
							"---\nname: minha-skill\ndescription: Quando e como esta skill deve ser usada.\n---\n# Instruções\n..."
						}
					/>
				</label>
				<label>
					Origem
					<input
						type="url"
						className="v2-input"
						value={sourceRef}
						onChange={(e) => setSourceRef(e.target.value)}
						placeholder="https://github.com/autor/repositorio/tree/main/skill"
					/>
				</label>
				<label>
					Disponibilidade
					<select
						className="v2-select"
						value={botID}
						onChange={(e) => setBotID(e.target.value)}
					>
						<option value="">Workspace inteiro</option>
						{bots.map((bot) => (
							<option key={bot.id} value={bot.id}>
								{bot.name} · @{bot.nickname}
							</option>
						))}
					</select>
				</label>
				<button
					type="submit"
					className="v2-btn v2-btn-primary"
					disabled={busy || !skillMD.trim()}
				>
					{busy ? "Importando…" : "Importar Skill"}
				</button>
			</form>

			<h3>Instaladas</h3>
			{skills.length === 0 ? (
				<p className="cb-hint">Nenhuma Skill instalada neste workspace.</p>
			) : (
				skills.map((skill) => (
					<div
						className="cb-plugin"
						key={skill.id}
						style={{ flexDirection: "column", alignItems: "stretch", gap: 8 }}
					>
						<div
							style={{
								display: "flex",
								justifyContent: "space-between",
								alignItems: "flex-start",
								gap: 8,
							}}
						>
							<div>
								<strong>{skill.name}</strong>
								<div>
									<small>{skill.description}</small>
								</div>
								<div>
									<small>
										{skill.bot_id
											? bots.find((bot) => bot.id === skill.bot_id)?.name ||
												skill.bot_id
											: "Workspace"}
										{" · "}
										{skill.source_kind || "learned"}
										{" · confiança: "}
										{skill.trust_level || "workspace"}
										{" · "}
										{skill.usage_count} uso{skill.usage_count === 1 ? "" : "s"}
										{skill.source_version ? ` · v${skill.source_version}` : ""}
									</small>
								</div>
							</div>
							<div style={{ display: "flex", gap: 6 }}>
								<button
									type="button"
									className="v2-mini-btn"
									disabled={busy}
									onClick={() => void openRevisions(skill)}
								>
									{revisionsFor === skill.id
										? "Fechar Revisões"
										: "Revisões Imutáveis"}
								</button>
								<button
									type="button"
									disabled={busy}
									onClick={() => void toggle(skill)}
								>
									{skill.enabled === false ? "Ativar" : "Desativar"}
								</button>
							</div>
						</div>

						{revisionsFor === skill.id && (
							<div
								style={{
									padding: 10,
									borderRadius: 10,
									background: "var(--v2-surface-2)",
									display: "flex",
									flexDirection: "column",
									gap: 8,
								}}
							>
								<strong style={{ fontSize: 12 }}>
									Criar Nova Revisão Imutável
								</strong>
								<input
									className="v2-input"
									value={editingDesc}
									onChange={(e) => setEditingDesc(e.target.value)}
									placeholder="Descrição"
								/>
								<textarea
									className="v2-textarea"
									rows={4}
									value={editingProc}
									onChange={(e) => setEditingProc(e.target.value)}
								/>
								<button
									type="button"
									className="v2-btn v2-btn-primary"
									disabled={busy}
									onClick={() => void saveNewRevision(skill.id)}
								>
									Salvar Nova Revisão
								</button>
								<strong style={{ fontSize: 12, marginTop: 4 }}>
									Histórico ({revisions.length} revisões)
								</strong>
								{revisions.map((rev) => (
									<div
										key={rev.revision}
										style={{
											display: "flex",
											justifyContent: "space-between",
											alignItems: "center",
											fontSize: 12,
											padding: "6px 8px",
											borderRadius: 8,
											background: "var(--v2-surface)",
										}}
									>
										<div>
											<strong>v{rev.revision}</strong> · hash{" "}
											<code>{rev.content_hash.slice(0, 10)}</code> ·{" "}
											{rev.created_by || "bot"}
										</div>
										<button
											type="button"
											className="v2-mini-btn"
											disabled={busy}
											onClick={() =>
												void restoreRevision(skill.id, rev.revision)
											}
										>
											Restaurar v{rev.revision}
										</button>
									</div>
								))}
							</div>
						)}
					</div>
				))
			)}
		</div>
	);
}
