import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiError as PublicApiError } from "../src/api.ts";
import { ApiError, parseResponse } from "../src/api-transport.ts";

test("public API retains the same error class", () => {
	assert.equal(PublicApiError, ApiError);
});

test("valid JSON and explicit empty success responses", async () => {
	assert.deepEqual(await parseResponse(new Response('{"ready":true}')), {
		ready: true,
	});
	assert.equal(await parseResponse(new Response(null, { status: 204 })), null);
	assert.equal(await parseResponse(new Response(null, { status: 205 })), null);
});

test("malformed successful responses never resolve as valid data", async () => {
	for (const payload of ["<html>fixture</html>", '{"missing":', ""]) {
		await assert.rejects(
			parseResponse(new Response(payload)),
			(error: unknown) =>
				error instanceof ApiError &&
				error.status === 200 &&
				error.code === "INVALID_RESPONSE",
		);
	}
});

test("typed API errors preserve status and server-provided string fields", async () => {
	const response = new Response(
		JSON.stringify({ error: { code: "CONFLICT", message: "Conflito" } }),
		{ status: 409 },
	);
	await assert.rejects(
		parseResponse(response),
		(error: unknown) =>
			error instanceof ApiError &&
			error.status === 409 &&
			error.code === "CONFLICT" &&
			error.message === "Conflito",
	);
});

test("malformed error envelopes use stable generic messages", async () => {
	for (const payload of [
		"<html>private fixture</html>",
		'{"error":{"code":123,"message":{"secret":"fixture"}}}',
		'{"error":null}',
	]) {
		await assert.rejects(
			parseResponse(new Response(payload, { status: 502 })),
			(error: unknown) =>
				error instanceof ApiError &&
				error.status === 502 &&
				error.code === "REQUEST_FAILED" &&
				error.message === "Falha HTTP 502",
		);
	}
});

test("multipart requests preserve browser boundary and disable caching", async () => {
	const { apiPostForm } = await import("../src/api-transport.ts");
	const original = globalThis.fetch;
	const form = new FormData();
	form.append("file", new File(["fixture"], "example.txt"));
	let calls = 0;
	try {
		globalThis.fetch = (async (
			url: string | URL | Request,
			options?: RequestInit,
		) => {
			calls++;
			assert.equal(url, "/fixture");
			assert.equal(options?.method, "POST");
			assert.equal(options?.credentials, "same-origin");
			assert.equal(options?.cache, "no-store");
			assert.equal(options?.body, form);
			assert.equal(options?.headers, undefined);
			return new Response('{"ok":true}');
		}) as typeof fetch;
		assert.deepEqual(await apiPostForm("/fixture", form), { ok: true });
		assert.equal(calls, 1);
	} finally {
		globalThis.fetch = original;
	}
});

test("multipart import errors preserve specific fallback and reject malformed success", async () => {
	const { apiPostForm } = await import("../src/api-transport.ts");
	const original = globalThis.fetch;
	const fallback = { code: "IMPORT_FAILED", message: "Falha ao importar ZIP." };
	try {
		globalThis.fetch = (async () =>
			new Response("<html>fixture</html>", { status: 502 })) as typeof fetch;
		await assert.rejects(
			apiPostForm("/fixture", new FormData(), fallback),
			(error: unknown) =>
				error instanceof ApiError &&
				error.code === fallback.code &&
				error.message === fallback.message,
		);
		globalThis.fetch = (async () => new Response("invalid")) as typeof fetch;
		await assert.rejects(
			apiPostForm("/fixture", new FormData(), fallback),
			(error: unknown) =>
				error instanceof ApiError && error.code === "INVALID_RESPONSE",
		);
	} finally {
		globalThis.fetch = original;
	}
});
