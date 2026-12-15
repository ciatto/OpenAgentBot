import { useEffect, useState } from "react";
import {
	createCRMInteraction,
	deleteCRMContact,
	listCRMContacts,
	listCRMInteractions,
	saveCRMContact,
} from "../../api";
import type { Bot, CRMContact, CRMInteraction } from "../../types";

const STAGES = [
	{ id: "", label: "Todos" },
	{ id: "lead", label: "Lead" },
	{ id: "qualified", label: "Qualificado" },
	{ id: "proposal", label: "Proposta" },
	{ id: "customer", label: "Cliente" },
	{ id: "archived", label: "Arquivado" },
];

export function CRMPanel({
	bots,
	initialContacts,
	initialInteractions,
}: {
	bots: Bot[];
	initialContacts?: CRMContact[];
	initialInteractions?: CRMInteraction[];
}) {
	const [contacts, setContacts] = useState<CRMContact[]>(initialContacts ?? []);
	const [stage, setStage] = useState("");
	const [query, setQuery] = useState("");
	const [selected, setSelected] = useState<CRMContact | null>(
		initialContacts?.[0] ?? null,
	);
	const [interactions, setInteractions] = useState<CRMInteraction[]>(
		initialInteractions ?? [],
	);
	const [showCreate, setShowCreate] = useState(false);
	const [form, setForm] = useState({
		name: "",
		email: "",
		phone: "",
		company: "",
		stage: "lead",
		notes: "",
		owner_bot_id: bots[0]?.id || "ciatto",
	});
	const [noteText, setNoteText] = useState("");
	const [error, setError] = useState("");

	const load = async (q = query, st = stage) => {
		try {
			const res = await listCRMContacts(q, st);
			setContacts(res.contacts || []);
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao carregar CRM.");
		}
	};

	useEffect(() => {
		if (!initialContacts) void load();
	}, []);

	const selectContact = async (c: CRMContact) => {
		setSelected(c);
		const res = await listCRMInteractions(c.id).catch(() => ({
			interactions: [],
		}));
		setInteractions(res.interactions || []);
	};

	const handleSave = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!form.name.trim()) return;
		setError("");
		try {
			const saved = await saveCRMContact(form);
			setShowCreate(false);
			setForm({
				name: "",
				email: "",
				phone: "",
				company: "",
				stage: "lead",
				notes: "",
				owner_bot_id: bots[0]?.id || "ciatto",
			});
			await load();
			await selectContact(saved);
		} catch (err) {
			setError(err instanceof Error ? err.message : "Erro ao salvar contato.");
		}
	};

	const handleLogInteraction = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!selected || !noteText.trim()) return;
		const created = await createCRMInteraction(selected.id, {
			summary: noteText.trim(),
			direction: "outbound",
			channel: "note",
		});
		setInteractions((prev) => [created, ...prev]);
		setNoteText("");
	};

	return (
		<div className="v2-page">
			<div className="v2-page-inner">
				<div
					style={{
						display: "flex",
						flexWrap: "wrap",
						justifyContent: "space-between",
						alignItems: "center",
						gap: 10,
					}}
				>
					<div>
						<h2 style={{ margin: 0 }}>CRM</h2>
						<p
							style={{
								margin: "4px 0 0",
								color: "var(--v2-muted)",
								fontSize: 13,
							}}
						>
							Leads vindos de WhatsApp, Telegram, Slack e Discord são vinculados
							automaticamente ao funil e aos agentes.
						</p>
					</div>
					<button
						type="button"
						className="v2-icon-btn primary"
						onClick={() => setShowCreate((v) => !v)}
					>
						{showCreate ? "Cancelar" : "+ Novo Contato"}
					</button>
				</div>

				{error && <div className="v2-toast err">{error}</div>}

				<div
					style={{
						display: "flex",
						flexWrap: "wrap",
						gap: 8,
						alignItems: "center",
					}}
				>
					{STAGES.map((s) => (
						<button
							key={s.id || "all"}
							type="button"
							className={`v2-icon-btn ${stage === s.id ? "primary" : ""}`}
							onClick={() => {
								setStage(s.id);
								void load(query, s.id);
							}}
						>
							{s.label}
						</button>
					))}
					<input
						type="search"
						className="v2-search-input"
						style={{ maxWidth: 260, marginLeft: "auto" }}
						placeholder="Buscar nome, e-mail ou empresa..."
						value={query}
						onChange={(e) => {
							setQuery(e.target.value);
							void load(e.target.value, stage);
						}}
					/>
				</div>

				{showCreate && (
					<form onSubmit={handleSave} className="v2-card v2-form-grid">
						<div className="v2-form-columns">
							<input
								className="v2-input"
								required
								placeholder="Nome *"
								value={form.name}
								onChange={(e) => setForm({ ...form, name: e.target.value })}
							/>
							<input
								className="v2-input"
								placeholder="E-mail"
								value={form.email}
								onChange={(e) => setForm({ ...form, email: e.target.value })}
							/>
							<input
								className="v2-input"
								placeholder="Telefone / WhatsApp"
								value={form.phone}
								onChange={(e) => setForm({ ...form, phone: e.target.value })}
							/>
						</div>
						<div className="v2-form-columns">
							<input
								className="v2-input"
								placeholder="Empresa"
								value={form.company}
								onChange={(e) => setForm({ ...form, company: e.target.value })}
							/>
							<select
								className="v2-select"
								style={{ maxWidth: "100%" }}
								value={form.stage}
								onChange={(e) => setForm({ ...form, stage: e.target.value })}
							>
								{STAGES.filter((s) => s.id).map((s) => (
									<option key={s.id} value={s.id}>
										{s.label}
									</option>
								))}
							</select>
							<button type="submit" className="v2-icon-btn primary">
								Salvar Contato
							</button>
						</div>
					</form>
				)}

				<div className="v2-crm-layout">
					<div className="v2-card" style={{ padding: 12 }}>
						<strong style={{ fontSize: 13 }}>
							Contatos ({contacts.length})
						</strong>
						<div className="v2-file-list">
							{contacts.length === 0 ? (
								<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
									Nenhum contato neste filtro.
								</div>
							) : (
								contacts.map((c) => (
									<div key={c.id} style={{ display: "flex", gap: 4 }}>
										<button
											type="button"
											className="v2-file-row"
											style={{
												borderColor:
													selected?.id === c.id
														? "var(--v2-accent)"
														: undefined,
											}}
											onClick={() => void selectContact(c)}
										>
											<span>
												<strong>{c.name}</strong>
												<small
													style={{ color: "var(--v2-muted)", marginLeft: 8 }}
												>
													{c.company || c.email || c.phone}
												</small>
											</span>
											<span className="v2-badge ok">{c.stage}</span>
										</button>
										<button
											type="button"
											className="v2-mini-btn"
											onClick={async () => {
												await deleteCRMContact(c.id);
												setContacts((prev) =>
													prev.filter((x) => x.id !== c.id),
												);
												if (selected?.id === c.id) setSelected(null);
											}}
										>
											×
										</button>
									</div>
								))
							)}
						</div>
					</div>

					<div className="v2-card" style={{ padding: 14 }}>
						{selected ? (
							<>
								<div
									style={{
										display: "flex",
										justifyContent: "space-between",
										alignItems: "center",
									}}
								>
									<h3 style={{ margin: 0 }}>{selected.name}</h3>
									<span className="v2-badge ok">{selected.stage}</span>
								</div>
								<div style={{ fontSize: 12, color: "var(--v2-text-soft)" }}>
									{selected.company && <div>Empresa: {selected.company}</div>}
									{selected.email && <div>E-mail: {selected.email}</div>}
									{selected.phone && <div>Telefone: {selected.phone}</div>}
								</div>
								<form
									onSubmit={handleLogInteraction}
									style={{ display: "flex", gap: 6 }}
								>
									<input
										className="v2-input"
										placeholder="Registrar interação / follow-up..."
										value={noteText}
										onChange={(e) => setNoteText(e.target.value)}
									/>
									<button type="submit" className="v2-icon-btn primary">
										+
									</button>
								</form>
								<div
									style={{ display: "flex", flexDirection: "column", gap: 6 }}
								>
									<strong style={{ fontSize: 12 }}>
										Linha do Tempo ({interactions.length})
									</strong>
									{interactions.map((it) => (
										<div
											key={it.id}
											style={{
												borderTop: "1px solid var(--v2-border)",
												paddingTop: 6,
												fontSize: 12,
											}}
										>
											<span className="v2-badge">
												{it.channel} · {it.direction}
											</span>
											<div style={{ marginTop: 4 }}>{it.summary}</div>
										</div>
									))}
								</div>
							</>
						) : (
							<div style={{ fontSize: 12.5, color: "var(--v2-muted)" }}>
								Selecione um contato para ver e registrar interações.
							</div>
						)}
					</div>
				</div>
			</div>
		</div>
	);
}
