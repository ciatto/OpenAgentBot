import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import { useEffect, useState } from "react";
import {
	deleteSharedTable,
	listSharedTables,
	saveSharedTable,
	upsertSharedTableRow,
} from "../../api";
import type { SharedTable } from "../../types";

export function TablesPane({
	initialTables,
}: {
	initialTables?: SharedTable[];
}) {
	const [tables, setTables] = useState<SharedTable[]>(initialTables ?? []);
	const [name, setName] = useState("");
	const [colsRaw, setColsRaw] = useState("item:Item:text,status:Status:status");
	const [selectedId, setSelectedId] = useState<string>(
		initialTables?.[0]?.id || "",
	);
	const [rowJson, setRowJson] = useState('{"item":"","status":"aberto"}');
	const [error, setError] = useState("");

	const load = async () => {
		const res = await listSharedTables().catch(() => ({ tables: [] }));
		setTables(res.tables || []);
		if (!selectedId && res.tables?.length) setSelectedId(res.tables[0].id);
	};

	useEffect(() => {
		if (!initialTables) void load();
	}, []);

	const create = async (e: React.FormEvent) => {
		e.preventDefault();
		if (!name.trim()) return;
		setError("");
		const schema_json = colsRaw
			.split(",")
			.map((s) => s.trim())
			.filter(Boolean)
			.map((part) => {
				const [key, label, type] = part.split(":");
				return {
					key: key || "col",
					label: label || key || "Coluna",
					type: type || "text",
				};
			});
		const saved = await saveSharedTable({ name: name.trim(), schema_json });
		setName("");
		setSelectedId(saved.id);
		await load();
	};

	const addRow = async () => {
		if (!selectedId) return;
		setError("");
		try {
			const values = JSON.parse(rowJson) as Record<string, unknown>;
			await upsertSharedTableRow(selectedId, values);
			await load();
		} catch {
			setError("JSON de linha inválido.");
		}
	};

	const selected = tables.find((t) => t.id === selectedId) || tables[0];

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
			<strong className="v2-section-icon">
				<WorkspaceIcon name="table" size={18} /> Tabelas Compartilhadas
			</strong>
			{error && <div className="v2-toast err">{error}</div>}

			<form
				onSubmit={create}
				className="v2-card"
				style={{ padding: 8, gap: 6 }}
			>
				<input
					className="v2-input"
					aria-label="Nome da tabela"
					placeholder="Nome da tabela"
					value={name}
					onChange={(e) => setName(e.target.value)}
				/>
				<input
					className="v2-input"
					aria-label="Definição das colunas"
					placeholder="col:Label:type,..."
					value={colsRaw}
					onChange={(e) => setColsRaw(e.target.value)}
				/>
				<button type="submit" className="v2-icon-btn primary">
					+ Criar Tabela
				</button>
			</form>

			{tables.length > 0 && (
				<div style={{ display: "flex", flexWrap: "wrap", gap: 4 }}>
					{tables.map((t) => (
						<button
							key={t.id}
							type="button"
							className={`v2-mini-btn ${selected?.id === t.id ? "primary" : ""}`}
							onClick={() => setSelectedId(t.id)}
						>
							{t.name} (r{t.revision})
						</button>
					))}
				</div>
			)}

			{selected && (
				<div className="v2-card" style={{ padding: 8, gap: 6 }}>
					<div
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
						}}
					>
						<strong style={{ fontSize: 12.5 }}>{selected.name}</strong>
						<div style={{ display: "flex", gap: 4 }}>
							<a
								href={`/api/tables/${encodeURIComponent(selected.id)}/export?format=csv`}
								target="_blank"
								rel="noopener noreferrer"
								className="v2-mini-btn"
								style={{ textDecoration: "none" }}
							>
								CSV
							</a>
							<button
								type="button"
								className="v2-mini-btn danger"
								onClick={() =>
									void deleteSharedTable(selected.id).then(() => load())
								}
							>
								Excluir
							</button>
						</div>
					</div>
					<div style={{ fontSize: 11.5, color: "var(--v2-muted)" }}>
						{selected.rows_json?.length || 0} linha(s)
					</div>
					{(selected.rows_json || []).slice(0, 10).map((row, i) => (
						<pre
							key={i}
							className="v2-diff"
							style={{ margin: 0, fontSize: 11 }}
						>
							{JSON.stringify(row)}
						</pre>
					))}
					<textarea
						className="v2-textarea"
						rows={2}
						value={rowJson}
						onChange={(e) => setRowJson(e.target.value)}
					/>
					<button
						type="button"
						className="v2-mini-btn primary"
						onClick={() => void addRow()}
					>
						+ Inserir Linha
					</button>
				</div>
			)}
		</div>
	);
}
