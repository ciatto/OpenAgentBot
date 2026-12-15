import { useEffect, useState } from "react";
import { fetchBotGitDiff } from "../../api";
import type { GitDiffResponse } from "../../types";

export function GitDiffPane({
	botId,
	initialData,
}: {
	botId: string;
	initialData?: GitDiffResponse | null;
}) {
	const [data, setData] = useState<GitDiffResponse | null>(initialData ?? null);
	const [loading, setLoading] = useState(false);
	const [error, setError] = useState("");

	const load = async () => {
		if (!botId) return;
		setLoading(true);
		setError("");
		try {
			setData(await fetchBotGitDiff(botId));
		} catch (e) {
			setError(e instanceof Error ? e.message : "Erro ao consultar git diff.");
		} finally {
			setLoading(false);
		}
	};

	useEffect(() => {
		if (!initialData) void load();
	}, [botId]);

	const lines = (data?.diff || "").split("\n");

	return (
		<div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
			<div
				style={{
					display: "flex",
					alignItems: "center",
					justifyContent: "space-between",
				}}
			>
				<strong style={{ fontSize: 13 }}>Git Status & Diff</strong>
				<button
					type="button"
					className="v2-icon-btn"
					onClick={() => void load()}
					disabled={loading}
				>
					↻ Atualizar
				</button>
			</div>

			{error && <div className="v2-toast err">{error}</div>}
			{loading && (
				<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
					Verificando repositório…
				</div>
			)}

			{data && !data.is_repo && (
				<div style={{ fontSize: 12, color: "var(--v2-muted)" }}>
					Este workspace ainda não é um repositório Git inicializado.
				</div>
			)}

			{data?.is_repo && (
				<>
					<div className="v2-card" style={{ padding: 10 }}>
						<strong style={{ fontSize: 12 }}>Arquivos modificados</strong>
						<pre className="v2-diff" style={{ margin: 0 }}>
							{data.status.trim() || "Working tree limpo."}
						</pre>
					</div>
					{data.diff.trim() ? (
						<div className="v2-diff" style={{ maxHeight: 420 }}>
							{lines.map((line, i) => {
								const cls =
									line.startsWith("+") && !line.startsWith("+++")
										? "v2-diff-add"
										: line.startsWith("-") && !line.startsWith("---")
											? "v2-diff-del"
											: line.startsWith("@@")
												? "v2-diff-hunk"
												: "";
								return (
									<span key={i} className={cls}>
										{line || " "}
									</span>
								);
							})}
						</div>
					) : null}
				</>
			)}
		</div>
	);
}
