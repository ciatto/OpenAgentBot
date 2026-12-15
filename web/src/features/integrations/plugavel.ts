import { ApiError, apiPost } from "../../api-transport";
import type { Plugin } from "../../types";

import {
	PLUGAVEL_ENDPOINT,
	plugavelAuthorizationURL,
} from "../../sdk/plugavel";
export {
	PLUGAVEL_ENDPOINT,
	isPlugavelEndpoint,
	plugavelConnections,
	plugavelAuthorizationURL,
	oauthReturnStatus,
} from "../../sdk/plugavel";

// Reuse the native owner-protected OAuth service. Never request, expose or
// transfer the Commander's token. Connector permissions remain server-side.
export async function beginPlugavelAuthorization(
	pluginID?: string,
): Promise<string> {
	const result = await apiPost<{ authorize_url: string }>(
		"/api/plugins/oauth/start",
		{
			name: "Plugável",
			endpoint: PLUGAVEL_ENDPOINT,
			scope: "ops.read",
			target_bots: [],
			...(pluginID ? { plugin_id: pluginID } : {}),
		},
	);
	return plugavelAuthorizationURL(
		result.authorize_url,
		typeof window !== "undefined" ? window.location.origin : undefined,
	);
}

export function plugavelConnectionError(error: unknown): string {
	if (error instanceof ApiError) {
		switch (error.code) {
			case "LOCAL_OAUTH_CLIENT_REQUIRED":
				return "O ambiente local precisa de um cliente OAuth próprio. Nenhuma autorização foi enviada para produção.";
			case "OAUTH_CALLBACK_REQUIRED":
				return "Configure o endereço de retorno OAuth desta instalação do AgentBot.";
			case "OAUTH_CLIENT_REGISTRATION_FAILED":
				return "O registro OAuth do AgentBot não foi aceito pelo gateway. É necessário configurar um cliente oficial com endereço de retorno autorizado para este ambiente.";
			case "OAUTH_DISCOVERY_FAILED":
				return "Não foi possível consultar a configuração OAuth do gateway.";
		}
		if (error.status === 403)
			return "Somente um proprietário autorizado pode conectar integrações neste workspace.";
	}
	return "Não foi possível iniciar a autorização. Nenhuma conexão foi confirmada.";
}
export function filterRegisteredTools(tools: Plugin["tools"], query: string) {
	const q = query.trim().toLocaleLowerCase("pt-BR");
	return tools.filter(
		(t) =>
			!q ||
			(t.name + " " + t.description).toLocaleLowerCase("pt-BR").includes(q),
	);
}
