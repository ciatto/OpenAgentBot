import { ApiError, apiDelete, apiGet, apiPost } from "../../api-transport";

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
