import { useState } from "react";
import { BrowserVisionAuthorization } from "./BrowserVisionAuthorization";
import type { Plugin } from "../../types";
import { WorkspaceIcon } from "../shell/WorkspaceIcon";
import {
	beginPlugavelAuthorization,
	plugavelConnections,
	plugavelConnectionError,
	filterRegisteredTools,
} from "./plugavel";

export function PlugavelPanel({
	plugins,
	onRefresh,
}: {
	plugins: readonly Plugin[];
	onRefresh?: () => Promise<void>;
}) {
	const connections = plugavelConnections(plugins);
	const enabled = connections.filter((plugin) => plugin.enabled);
	const [busy, setBusy] = useState(false);
	const [refreshing, setRefreshing] = useState(false);
	const [refreshError, setRefreshError] = useState(false);
	const refresh = async () => {
		if (!onRefresh || refreshing) return;
		setRefreshing(true);
		setRefreshError(false);
		try {
			await onRefresh();
		} catch {
			setRefreshError(true);
		} finally {
			setRefreshing(false);
		}
	};
	const [query, setQuery] = useState("");
	const [authorize, setAuthorize] = useState("");
	const [error, setError] = useState("");
	const connect = async (pluginID?: string) => {
		setBusy(true);
		setAuthorize("");
		setError("");
		try {
			setAuthorize(await beginPlugavelAuthorization(pluginID));
		} catch (err) {
			setError(plugavelConnectionError(err));
		} finally {
			setBusy(false);
		}
	};
	return (
		<section className="v2-card v2-plugavel-panel" aria-label="Plugável">
			<div className="v2-plugavel-heading">
				<h3 className="v2-section-icon">
					<WorkspaceIcon name="flow" size={18} /> Plugável
				</h3>
				{onRefresh && (
					<button
						type="button"
						className="v2-btn"
						disabled={refreshing}
						onClick={() => void refresh()}
					>
						{refreshing ? "Atualizando…" : "Atualizar catálogo"}
					</button>
				)}
			</div>
			{refreshError && (
				<p role="alert">
					Não foi possível atualizar o catálogo. As informações anteriores foram
					mantidas.
				</p>
			)}
			<p>
				Uma conexão central ao CIATTO Ops. O catálogo e as permissões são
				gerenciados no gateway.
			</p>
			{connections.length > 0 && (
				<div
					className="v2-plugavel-summary"
					aria-label="Resumo de conexões cadastradas"
				>
					<div>
						<strong>{connections.length}</strong>
						<span>Cadastradas</span>
					</div>
					<div>
						<strong>{enabled.length}</strong>
						<span>Habilitadas</span>
					</div>
					<div>
						<strong>
							{enabled.reduce((sum, p) => sum + p.tools.length, 0)}
						</strong>
						<span>Ferramentas cadastradas</span>
					</div>
				</div>
			)}

			{connections.length > 1 && (
				<p role="status">
					Existem várias conexões ao gateway. Revise-as antes de adicionar
					outra.
				</p>
			)}
			{connections.length > 0 ? (
				<>
					<strong>
						{enabled.length > 0
							? "Conexão cadastrada e habilitada"
							: "Conexões desabilitadas"}
					</strong>
					<label className="v2-plugavel-search">
						<span>Buscar no catálogo cadastrado</span>
						<input
							type="search"
							className="v2-input"
							value={query}
							onChange={(e) => setQuery(e.target.value)}
							placeholder="Nome ou descrição da ferramenta"
						/>
					</label>
					{connections.map((plugin) => (
						<div key={plugin.id} className="v2-plugavel-connection">
							<strong>{plugin.name}</strong>
							<span>{plugin.enabled ? "Habilitada" : "Desabilitada"}</span>
							<span>
								{plugin.tools.length} ferramentas no catálogo cadastrado
							</span>
							<span>
								{plugin.auth_type === "oauth"
									? "OAuth"
									: plugin.auth_type === "token"
										? "Token"
										: "Sem autenticação"}
							</span>
							{plugin.auth_type === "oauth" && (
								<button
									type="button"
									className="v2-btn"
									disabled={busy}
									onClick={() => void connect(plugin.id)}
								>
									{busy ? "Preparando…" : "Renovar autorização"}
								</button>
							)}
							<details className="v2-plugavel-tools">
								<summary>Catálogo registrado ({plugin.tools.length})</summary>
								<ul>
									{filterRegisteredTools(plugin.tools, query)
										.slice(0, 200)
										.map((tool, index) => (
											<li key={index}>
												<strong>{tool.name}</strong>
												<span>{tool.description}</span>
											</li>
										))}
								</ul>
								{filterRegisteredTools(plugin.tools, query).length > 200 && (
									<p>Exibindo as primeiras 200 ferramentas.</p>
								)}
							</details>
						</div>
					))}
					<p>
						A disponibilidade atual e os acessos de cada agente dependem da
						autorização no servidor.
					</p>
				</>
			) : (
				<>
					<div className="v2-plugavel-empty">
						<div className="v2-plugavel-emblem">
							<WorkspaceIcon name="flow" size={28} />
						</div>
						<strong>Conecte seus aplicativos</strong>
						<p>
							Nenhuma conexão Plugável cadastrada neste workspace. Para
							consultar as contas e aplicativos reais, primeiro é necessária uma
							autorização válida.
						</p>
					</div>
					<button
						type="button"
						className="v2-btn v2-btn-primary"
						disabled={busy}
						onClick={() => void connect()}
					>
						<WorkspaceIcon name="shield" size={16} />{" "}
						{busy ? "Preparando autorização…" : "Conectar Plugável"}
					</button>
					<p>A autorização inicial é de leitura. Não cole tokens no chat.</p>
				</>
			)}
			{authorize && (
				<a className="v2-btn v2-btn-primary" href={authorize} rel="noreferrer">
					Continuar autorização OAuth
				</a>
			)}
			{error && (
				<div role="alert" className="v2-plugavel-error">
					<strong>Conexão não concluída</strong>
					<p>{error}</p>
				</div>
			)}
			<BrowserVisionAuthorization />
		</section>
	);
}
