export class ApiError extends Error {
	status: number;
	code: string;

	constructor(status: number, code: string, message: string) {
		super(message);
		this.status = status;
		this.code = code;
	}
}

export function newIdempotencyKey(prefix = "msg"): string {
	if (
		typeof crypto !== "undefined" &&
		typeof crypto.randomUUID === "function"
	) {
		return `${prefix}_${crypto.randomUUID()}`;
	}
	return `${prefix}_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 12)}`;
}

type ErrorFallback = { code: string; message: string };

export async function parseResponse<T>(
	res: Response,
	fallback?: ErrorFallback,
): Promise<T> {
	if (res.status === 204 || res.status === 205) {
		return null as T;
	}
	let data: unknown;
	try {
		data = await res.json();
	} catch {
		if (res.ok) {
			throw new ApiError(
				res.status,
				"INVALID_RESPONSE",
				"Resposta inválida do servidor.",
			);
		}
		data = null;
	}
	if (!res.ok) {
		const envelope =
			data !== null && typeof data === "object"
				? (data as Record<string, unknown>).error
				: null;
		const fields =
			envelope !== null && typeof envelope === "object"
				? (envelope as Record<string, unknown>)
				: {};
		const code =
			typeof fields.code === "string" && fields.code
				? fields.code
				: (fallback?.code ?? "REQUEST_FAILED");
		const message =
			typeof fields.message === "string" && fields.message
				? fields.message
				: (fallback?.message ?? "Falha HTTP " + res.status);
		throw new ApiError(res.status, code, message);
	}
	return data as T;
}

export async function apiGet<T>(url: string): Promise<T> {
	const res = await fetch(url, {
		method: "GET",
		credentials: "same-origin",
		cache: "no-store",
	});
	return parseResponse<T>(res);
}

export async function apiPost<T>(
	url: string,
	body?: unknown,
	extraHeaders?: Record<string, string>,
): Promise<T> {
	const headers: Record<string, string> = {
		...(extraHeaders ?? {}),
	};
	if (body !== undefined) {
		headers["Content-Type"] = "application/json";
	}
	const res = await fetch(url, {
		method: "POST",
		credentials: "same-origin",
		cache: "no-store",
		headers,
		body: body === undefined ? undefined : JSON.stringify(body),
	});
	return parseResponse<T>(res);
}

export async function apiDelete<T>(url: string): Promise<T> {
	const res = await fetch(url, {
		method: "DELETE",
		credentials: "same-origin",
		cache: "no-store",
	});
	return parseResponse<T>(res);
}

export async function apiPostForm<T>(
	url: string,
	form: FormData,
	fallback?: ErrorFallback,
): Promise<T> {
	const res = await fetch(url, {
		method: "POST",
		credentials: "same-origin",
		cache: "no-store",
		body: form,
	});
	return parseResponse<T>(res, fallback);
}
