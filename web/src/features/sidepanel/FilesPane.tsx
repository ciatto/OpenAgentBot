import { useEffect, useState } from "react";
import { apiUpload, listBotFiles, readBotFileContent } from "../../api";
import type { FileContentResponse, FileEntry } from "../../types";

export function FilesPane({
	botId,
	initialPath = "",
	initialEntries,
	initialPreview = null,
}: {
	botId: string;
	initialPath?: string;
	initialEntries?: FileEntry[];
	initialPreview?: FileContentResponse | null;
}) {
	const [path, setPath] = useState(initialPath);
	const [entries, setEntries] = useState<FileEntry[]>(initialEntries ?? []);
	const [workDir, setWorkDir] = useState("");
	const [preview, setPreview] = useState<FileContentResponse | null>(
		initialPreview,
	);
	const [loading, setLoading] = useState(false);
	const [error, setError] = useState("");

	const load = async (nextPath: string) => {
		if (!botId) return;
		setLoading(true);
		setError("");
		try {
			const res = await listBotFiles(botId, nextPath);
			setPath(res.path || "");
			setEntries(res.entries || []);
			if (res.workspace_dir) setWorkDir(res.workspace_dir);
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao listar arquivos.");
		} finally {
			setLoading(false);
		}
	};

	useEffect(() => {
		if (!initialEntries) {
			void load("");
		}
	}, [botId]);

	const openFile = async (entry: FileEntry) => {
		if (entry.is_dir) {
			setPreview(null);
			await load(entry.path);
			return;
		}
		setLoading(true);
		setError("");
		try {
			const data = await readBotFileContent(botId, entry.path);
			setPreview(data);
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao ler arquivo.");
		} finally {
			setLoading(false);
		}
	};

	const parts = path ? path.split("/").filter(Boolean) : [];

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
			<div
				style={{
					display: "flex",
					alignItems: "center",
					justifyContent: "space-between",
					gap: 6,
				}}
			>
				<strong style={{ fontSize: 13 }}>Arquivos do Workspace</strong>
				<div style={{ display: "flex", gap: 6 }}>
					<label className="v2-icon-btn" style={{ cursor: "pointer" }}>
						Upload
						<input
							type="file"
							hidden
							onChange={async (e) => {
								const f = e.target.files?.[0];
								e.target.value = "";
								if (!f) return;
								setLoading(true);
								try {
									await apiUpload(botId, f);
									await load(path);
								} catch (err) {
									setError(
										err instanceof Error ? err.message : "Falha no upload.",
									);
								} finally {
									setLoading(false);
								}
							}}
						/>
					</label>
					<button
						type="button"
						className="v2-icon-btn"
						onClick={() => void load(path)}
					>
						↻
					</button>
				</div>
			</div>

			{workDir && (
				<div
					style={{
						fontSize: 11,
						color: "var(--v2-muted)",
						overflowWrap: "anywhere",
					}}
				>
					{workDir}
				</div>
			)}

			<div
				style={{
					display: "flex",
					flexWrap: "wrap",
					gap: 4,
					alignItems: "center",
				}}
			>
				<button
					type="button"
					className="v2-mini-btn"
					onClick={() => {
						setPreview(null);
						void load("");
					}}
				>
					raiz
				</button>
				{parts.map((seg, idx) => {
					const prefix = parts.slice(0, idx + 1).join("/");
					return (
						<button
							key={prefix}
							type="button"
							className="v2-mini-btn"
							onClick={() => {
								setPreview(null);
								void load(prefix);
							}}
						>
							/ {seg}
						</button>
					);
				})}
			</div>

			{error && <div className="v2-toast err">{error}</div>}
			{loading && (
				<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
					Carregando…
				</div>
			)}

			<div className="v2-file-list">
				{entries.length === 0 ? (
					<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
						Diretório vazio.
					</div>
				) : (
					entries.map((ent) => (
						<button
							key={ent.path}
							type="button"
							className="v2-file-row"
							onClick={() => void openFile(ent)}
						>
							<span>
								{ent.is_dir ? "📁" : "📄"} {ent.name}
							</span>
							<small style={{ color: "var(--v2-muted)" }}>
								{ent.is_dir ? "pasta" : `${ent.size} B`}
							</small>
						</button>
					))
				)}
			</div>

			{preview && (
				<div className="v2-card" style={{ padding: 10 }}>
					<div
						style={{
							display: "flex",
							justifyContent: "space-between",
							alignItems: "center",
							gap: 8,
						}}
					>
						<strong style={{ fontSize: 12 }}>{preview.name}</strong>
						<div style={{ display: "flex", gap: 6 }}>
							<a
								className="v2-mini-btn"
								href={`/api/bots/${encodeURIComponent(botId)}/files/content?path=${encodeURIComponent(preview.path)}&download=1`}
								target="_blank"
								rel="noopener noreferrer"
							>
								Baixar
							</a>
							<button
								type="button"
								className="v2-mini-btn"
								onClick={() => setPreview(null)}
							>
								×
							</button>
						</div>
					</div>
					{preview.binary ? (
						<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
							Arquivo binário ({preview.mime_type}, {preview.size} bytes)
						</div>
					) : (
						<pre
							className="v2-diff"
							style={{ margin: 0, maxHeight: 280, whiteSpace: "pre-wrap" }}
						>
							{preview.content || ""}
						</pre>
					)}
				</div>
			)}
		</div>
	);
}
