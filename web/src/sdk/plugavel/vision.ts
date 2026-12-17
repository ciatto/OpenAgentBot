// Portable local Browser Use OAuth link contract. No credentials or network.
export const VISION_ROUTER_RESOURCE = "https://api.plugavel.com";
export const VISION_CORE_ISSUER = "https://id.ciatto.app";
export const VISION_SCOPES = "openid organizations.read ai:models:read ai:generate";
export const VISION_CALLBACK = "/api/browser-vision/oauth/callback";

export function isVisionLocalOrigin(origin: string): boolean {
	try {
		const u = new URL(origin);
		return u.protocol === "http:" && u.hostname === "127.0.0.1" &&
			Boolean(u.port) && !u.username && !u.password &&
			u.pathname === "/" && !u.search && !u.hash;
	} catch {
		return false;
	}
}

export function visionAuthorizationURL(value: unknown, origin: string): string {
	if (typeof value !== "string" || !isVisionLocalOrigin(origin)) throw new Error("Autorização local inválida.");
	const u = new URL(value);
	if (u.origin !== VISION_CORE_ISSUER || u.pathname !== "/oauth/authorize" ||
		u.username || u.password || u.hash) throw new Error("Destino OAuth inválido.");
	const q = u.searchParams;
	const fields = ["response_type", "client_id", "redirect_uri", "resource", "scope", "state", "code_challenge_method", "code_challenge"];
	if ([...q.keys()].length !== fields.length || fields.some(k => q.getAll(k).length !== 1)) throw new Error("Solicitação OAuth inválida.");
	if (q.get("response_type") !== "code" || q.get("resource") !== VISION_ROUTER_RESOURCE ||
		q.get("scope") !== VISION_SCOPES || q.get("code_challenge_method") !== "S256" ||
		!/^mcp_[A-Za-z0-9_-]+$/.test(q.get("client_id") ?? "") ||
		!/^[A-Za-z0-9_-]{43}$/.test(q.get("state") ?? "") ||
		!/^[A-Za-z0-9_-]{43}$/.test(q.get("code_challenge") ?? "") ||
		q.get("redirect_uri") !== new URL(VISION_CALLBACK, origin).href) throw new Error("Solicitação OAuth não corresponde ao cliente local.");
	return u.href;
}
