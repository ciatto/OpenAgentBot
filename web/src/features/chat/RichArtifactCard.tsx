import type { MessageArtifact } from "../../types";

export function RichArtifactCard({ artifact }: { artifact: MessageArtifact }) {
	if (!artifact) return null;
	if (artifact.kind === "html") {
		return (
			<div className="v2-card" style={{ padding: 8, gap: 6 }}>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						fontSize: 12,
					}}
				>
					<strong>
						✨ Artifact Interativo: {artifact.title || "HTML Preview"}
					</strong>
					<span className="v2-badge ok">sandboxed</span>
				</div>
				<iframe
					title={artifact.title || "Ciatto Interactive Artifact"}
					sandbox=""
					srcDoc={artifact.content || ""}
					style={{
						width: "100%",
						minHeight: 180,
						border: "1px solid var(--v2-border)",
						borderRadius: 8,
						background: "#fff",
					}}
				/>
			</div>
		);
	}
	if (artifact.kind === "svg" || artifact.kind === "mermaid") {
		return (
			<div className="v2-card" style={{ padding: 8, gap: 6 }}>
				<div
					style={{
						display: "flex",
						justifyContent: "space-between",
						alignItems: "center",
						fontSize: 12,
					}}
				>
					<strong>
						📊 Diagrama: {artifact.title || artifact.kind.toUpperCase()}
					</strong>
					<span className="v2-badge">{artifact.kind}</span>
				</div>
				<pre className="v2-diff" style={{ margin: 0, whiteSpace: "pre-wrap" }}>
					{artifact.content}
				</pre>
			</div>
		);
	}
	if (artifact.kind === "video" || artifact.kind === "audio") {
		return (
			<div className="v2-card" style={{ padding: 8, gap: 6 }}>
				<strong style={{ fontSize: 12 }}>
					🎬 Mídia Gerada: {artifact.title || artifact.kind}
				</strong>
				{artifact.url && (
					<a
						href={artifact.url}
						target="_blank"
						rel="noopener noreferrer"
						className="v2-icon-btn"
						style={{ width: "fit-content", textDecoration: "none" }}
					>
						Abrir {artifact.kind}
					</a>
				)}
			</div>
		);
	}
	return null;
}
