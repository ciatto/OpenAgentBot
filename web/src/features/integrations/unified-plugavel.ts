import { ApiError, apiDelete, apiGet, apiPost, parseResponse } from "../../api-transport";

export type UnifiedConnectionState = "disabled" | "disconnected" | "connected" | "expired" | "unverified";

export interface UnifiedConnection {
	state: UnifiedConnectionState;
}

const base = "/api/plugins/plugavel";
const consentOrigin = "https://id.ciatto.app";
const consentPath = "/oauth/authorize";

export function readUnifiedConnection(raw: unknown): UnifiedConnection {
	if (!raw || typeof raw !== "object") throw new Error("invalid Plugável status");
	const status = raw as Record<string, unknown>;
	if (typeof status.available !== "boolean" || typeof status.connected !== "boolean") {
		throw new Error("invalid Plugável status");
	}
	if (!status.available && !status.connected) return { state: "disabled" };
	if (status.available && status.connected && status.reason === "connected") return { state: "connected" };
	if (status.available && !status.connected) {
		switch (status.reason) {
			case "expired": return { state: "expired" };
			case "upstream_unverified": return { state: "unverified" };
			case "disconnected": return { state: "disconnected" };
		}
	}
	throw new Error("invalid Plugável status");
}

export function verifiedPlugavelConsentURL(raw: unknown): string {
	if (typeof raw !== "string") throw new Error("missing Plugável authorization");
	const url = new URL(raw);
	if (
		url.origin !== consentOrigin ||
		url.pathname !== consentPath ||
		url.username ||
		url.password ||
		url.hash ||
		url.searchParams.getAll("resource").length !== 1 ||
		url.searchParams.get("resource") !== "https://api.plugavel.com/v1/integrations/unified"
	) {
		throw new Error("invalid Plugável authorization address");
	}
	return url.href;
}

export async function unifiedPlugavelStatus(): Promise<UnifiedConnection> {
	try {
		return readUnifiedConnection(await apiGet<unknown>(base));
	} catch (error) {
		if (error instanceof ApiError && error.status === 404) {
			return { state: "disabled" };
		}
		throw error;
	}
}

export async function startUnifiedPlugavel(): Promise<string> {
	const result = await apiPost<{ authorize_url?: unknown }>(base + "/oauth/start", {});
	return verifiedPlugavelConsentURL(result?.authorize_url);
}

export async function revokeUnifiedPlugavel(): Promise<boolean> {
	const result = await apiDelete<{ connected?: unknown; remote_revoked?: unknown }>(base);
	if (result?.connected !== false) throw new Error("invalid Plugável disconnect response");
	return result.remote_revoked === true;
}

export async function testUnifiedPlugavel(): Promise<void> {
	const result = await apiPost<{ ai?: unknown; mcp_read?: unknown }>(base + "/test", {});
	if (result?.ai !== true || result?.mcp_read !== true) {
		throw new Error("Plugável test did not verify both services");
	}
}

export async function listUnifiedPlugavelModels(): Promise<string[]> {
	const result = await apiGet<{ models?: unknown }>(base + "/models");
	if (!Array.isArray(result?.models)) throw new Error("invalid Plugável models");
	const models = result.models.map((entry: unknown) => {
		const id = (entry as { id?: unknown } | null)?.id;
		if (typeof id !== "string" || id.trim() !== id || id.length === 0 || id.length > 256) {
			throw new Error("invalid Plugável model");
		}
		return id;
	});
	return [...new Set(models)];
}

export async function selectUnifiedPlugavelModel(botId: string, model: string): Promise<void> {
	const result = await parseResponse<{ provider_id?: unknown; model_id?: unknown }>(
		await fetch(base + "/bots/" + encodeURIComponent(botId) + "/model", {
			method: "PUT",
			credentials: "same-origin",
			cache: "no-store",
			headers: { "Content-Type": "application/json" },
			body: JSON.stringify({ model }),
		}),
	);
	if (result?.provider_id !== "plugavel" || result?.model_id !== model) {
		throw new Error("invalid Plugável model confirmation");
	}
}
