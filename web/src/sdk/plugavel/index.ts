// Portable presentation contract. No credentials, network access, or
// agent execution are handled by this module.
export const PLUGAVEL_ENDPOINT = "https://ops.ciatto.app/mcp";

export function isPlugavelEndpoint(value: string): boolean {
	try {
		const url = new URL(value.trim());
		return (
			url.protocol === "https:" &&
			url.hostname === "ops.ciatto.app" &&
			!url.username &&
			!url.password &&
			!url.search &&
			!url.hash &&
			!url.port &&
			url.pathname.replace(/\/+$/, "") === "/mcp" &&
			!value.includes("?") &&
			!value.includes("#")
		);
	} catch {
		return false;
	}
}

export function plugavelConnections<T extends { endpoint: string }>(
	plugins: readonly T[],
) {
	return plugins.filter((plugin) => isPlugavelEndpoint(plugin.endpoint));
}

export function plugavelAuthorizationURL(
	value: unknown,
	currentOrigin?: string,
): string {
	if (typeof value !== "string") throw new Error("Autorização indisponível.");
	let url: URL;
	try {
		url = new URL(value);
	} catch {
		throw new Error("Destino OAuth inválido.");
	}
	const params = url.searchParams;
	// Reject ambiguous critical parameters before using the returned URL.
	for (const key of ["response_type", "code_challenge_method", "code_challenge", "client_id", "state", "redirect_uri"]) {
		if (params.getAll(key).length !== 1 || !params.get(key)?.trim()) {
			throw new Error("Destino de autorização Plugável não reconhecido.");
		}
	}

	if (
		url.protocol !== "https:" ||
		url.hostname !== "ops.ciatto.app" ||
		url.port ||
		url.username ||
		url.password ||
		url.hash ||
		url.pathname !== "/oauth/authorize" ||
		params.get("response_type") !== "code" ||
		params.get("code_challenge_method") !== "S256" ||
		!params.get("code_challenge") ||
		!params.get("client_id") ||
		!params.get("state") ||
		!params.get("redirect_uri")
	) {
		throw new Error("Destino de autorização Plugável não reconhecido.");
	}
	let callback: URL;
	try {
		callback = new URL(params.get("redirect_uri")!);
	} catch {
		throw new Error("Retorno OAuth não reconhecido.");
	}
	const isLoopback =
		callback.hostname === "127.0.0.1" || callback.hostname === "localhost" || callback.hostname === "[::1]";
	if (
		callback.pathname !== "/api/plugins/oauth/callback" ||
		callback.search ||
		callback.hash ||
		params.get("redirect_uri")!.includes("?") ||
		params.get("redirect_uri")!.includes("#") ||
		callback.username ||
		callback.password ||
		!(
			callback.protocol === "https:" ||
			(isLoopback && callback.protocol === "http:")
		)
	) {
		throw new Error("Retorno OAuth não reconhecido.");
	}
	if (currentOrigin) {
		let origin: URL;
		try {
			origin = new URL(currentOrigin);
		} catch {
			throw new Error("Endereço da sessão inválido.");
		}
		if (
			origin.username || origin.password ||
			origin.pathname !== "/" || origin.search || origin.hash ||
			callback.origin !== origin.origin
		) {
			throw new Error("Cliente OAuth não corresponde ao endereço da sessão.");
		}
	}
	return url.href;
}

export function oauthReturnStatus(
	value: unknown,
): { kind: "notice" | "error"; message: string } | null {
	switch (value) {
		case "connected":
			return {
				kind: "notice",
				message:
					"Autorização retornou. Confira as conexões cadastradas no workspace.",
			};
		case "authorization_denied":
			return { kind: "error", message: "Autorização não concedida." };
		case "expired_state":
		case "invalid_state":
		case "missing_state":
			return {
				kind: "error",
				message:
					"A solicitação expirou ou não é válida. Inicie uma nova conexão.",
			};
		case "local_client_required":
			return {
				kind: "error",
				message:
					"O ambiente local precisa de um cliente OAuth próprio, autorizado no gateway.",
			};
		case "token_exchange_failed":
		case "mcp_connection_failed":
		case "save_failed":
			return {
				kind: "error",
				message: "A conexão não foi confirmada. Revise a integração.",
			};
		default:
			return null;
	}
}
