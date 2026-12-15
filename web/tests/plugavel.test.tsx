import { ApiError } from "../src/api-transport";
import {
	filterRegisteredTools,
	plugavelConnectionError,
} from "../src/features/integrations/plugavel";
import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { PlugavelPanel } from "../src/features/integrations/PlugavelPanel";
import {
	isPlugavelEndpoint,
	plugavelAuthorizationURL,
	plugavelConnections,
} from "../src/features/integrations/plugavel";
import type { Plugin } from "../src/types";
const gateway: Plugin = {
	id: "demo",
	name: "CIATTO Ops",
	endpoint: "https://ops.ciatto.app/mcp",
	enabled: true,
	auth_type: "oauth",
	tools: [{ name: "ops.status", description: "Status" }],
	grants: {},
};
test("only exact canonical gateway endpoints match", () => {
	expect(isPlugavelEndpoint(gateway.endpoint)).toBe(true);
	for (const value of [
		"http://ops.ciatto.app/mcp",
		"https://ops.ciatto.app.example.org/mcp",
		"https://ops.ciatto.app:444/mcp",
		"https://ops.ciatto.app/mcp?x=1",
		"https://user@ops.ciatto.app/mcp",
		"https://ops.ciatto.app/other",
	])
		expect(isPlugavelEndpoint(value)).toBe(false);
	expect(
		plugavelConnections([
			gateway,
			{ ...gateway, endpoint: "https://example.org/mcp" },
		]),
	).toEqual([gateway]);
});
test("authorization links stay on the canonical gateway", () => {
	expect(
		plugavelAuthorizationURL(
			"https://ops.ciatto.app/oauth/authorize?state=demo&response_type=code&code_challenge_method=S256&code_challenge=fixture&client_id=ciatto-test&redirect_uri=https%3A%2F%2Fbot.ciatto.app%2Fapi%2Fplugins%2Foauth%2Fcallback",
		),
	).toContain("/oauth/authorize");
	for (const value of [
		"javascript:alert(1)",
		"https://example.org/oauth/authorize",
		"https://ops.ciatto.app/other",
	])
		expect(() => plugavelAuthorizationURL(value)).toThrow();
});
test("connection panel never presents stored metadata as live authorization", () => {
	const connected = renderToStaticMarkup(<PlugavelPanel plugins={[gateway]} />);
	expect(connected).toContain("Conexão cadastrada e habilitada");
	expect(connected).toContain("1 ferramentas no catálogo cadastrado");
	expect(connected).not.toContain("Conectar Plugável");
	expect(renderToStaticMarkup(<PlugavelPanel plugins={[]} />)).toContain(
		"Conectar Plugável",
	);
	expect(
		renderToStaticMarkup(
			<PlugavelPanel plugins={[{ ...gateway, enabled: false }]} />,
		),
	).not.toContain("Conectar Plugável");
});

test("gateway catalog lists registered tools without claiming live account availability", () => {
	const html = renderToStaticMarkup(
		<PlugavelPanel
			plugins={[
				gateway,
				{ ...gateway, id: "second", name: "Segunda conexão", enabled: false },
			]}
		/>,
	);
	expect(html).toContain("Resumo de conexões cadastradas");
	expect(html).toContain("ops.status");
	expect(html).toContain("Segunda conexão");
	expect(html).toContain("Desabilitada");
	expect(html).toContain("dependem da");
});

test("registered catalog filters without inventing account availability", () => {
	expect(filterRegisteredTools(gateway.tools, " STATUS ")).toEqual(
		gateway.tools,
	);
	expect(filterRegisteredTools(gateway.tools, "unregistered")).toEqual([]);
	const html = renderToStaticMarkup(<PlugavelPanel plugins={[]} />);
	expect(html).not.toContain("Resumo de conexões cadastradas");
	expect(html).toContain("Nenhuma conexão");
});
test("registration failure is actionable and does not display provider-supplied secrets", () => {
	expect(
		plugavelConnectionError(
			new ApiError(400, "OAUTH_CLIENT_REGISTRATION_FAILED", "internal-fixture"),
		),
	).toContain("cliente oficial");
	expect(
		plugavelConnectionError(new ApiError(403, "DENIED", "internal-fixture")),
	).toContain("proprietário autorizado");
	expect(plugavelConnectionError(new Error("internal-fixture"))).not.toContain(
		"internal-fixture",
	);
});

test("portable OAuth status contract never treats a return hint as proof of authorization", async () => {
	const { oauthReturnStatus } = await import("../src/sdk/plugavel");
	expect(oauthReturnStatus("connected")?.message).toContain("Confira");
	expect(oauthReturnStatus("local_client_required")?.kind).toBe("error");
	expect(oauthReturnStatus("expired_state")?.kind).toBe("error");
	expect(oauthReturnStatus("arbitrary provider message")).toBeNull();
	expect(
		plugavelConnectionError(
			new ApiError(409, "LOCAL_OAUTH_CLIENT_REQUIRED", "fixture"),
		),
	).toContain("cliente OAuth próprio");
});

test("catalog refresh is offered only with a supplied read action", () => {
	expect(
		renderToStaticMarkup(
			<PlugavelPanel plugins={[]} onRefresh={async () => {}} />,
		),
	).toContain("Atualizar catálogo");
	expect(renderToStaticMarkup(<PlugavelPanel plugins={[]} />)).not.toContain(
		"Atualizar catálogo",
	);
});

test("OAuth authorization requires a trusted PKCE callback and matching local origin", () => {
	const base = new URL("https://ops.ciatto.app/oauth/authorize");
	base.searchParams.set("state", "fixture");
	base.searchParams.set("client_id", "registered-client");
	base.searchParams.set("response_type", "code");
	base.searchParams.set("code_challenge", "fixture-challenge");
	base.searchParams.set("code_challenge_method", "S256");
	base.searchParams.set(
		"redirect_uri",
		"http://127.0.0.1:4320/api/plugins/oauth/callback",
	);
	expect(
		plugavelAuthorizationURL(base.href, "http://127.0.0.1:4320"),
	).toContain("code_challenge");
	expect(() =>
		plugavelAuthorizationURL(base.href, "http://localhost:4320"),
	).toThrow();
	expect(() =>
		plugavelAuthorizationURL(base.href, "https://bot.ciatto.app"),
	).toThrow();
	base.searchParams.delete("code_challenge_method");
	expect(() => plugavelAuthorizationURL(base.href)).toThrow();
	base.searchParams.set("code_challenge_method", "S256");
	base.searchParams.set(
		"redirect_uri",
		"https://bot.ciatto.app/api/plugins/oauth/callback",
	);
	expect(() =>
		plugavelAuthorizationURL(base.href, "http://127.0.0.1:4320"),
	).toThrow();
	expect(
		plugavelAuthorizationURL(base.href, "https://bot.ciatto.app"),
	).toContain("oauth/authorize");
});

test("registered OAuth connections offer explicit renewal without granting tools", () => {
	const html = renderToStaticMarkup(<PlugavelPanel plugins={[gateway]} />);
	expect(html).toContain("Renovar autorização");
	expect(html).not.toContain("Continuar autorização OAuth");
});
