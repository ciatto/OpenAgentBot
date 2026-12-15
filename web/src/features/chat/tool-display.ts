// Tool responses cross the JSON boundary and may contain structured values.
// Render only bounded text, never React children supplied by the provider.
export function toolDisplay(value: unknown): string {
	const hidden =
		/^(authorization|password|passwd|secret|token|access_token|refresh_token|api_key|apiKey|client_secret|cookie|set-cookie)$/i;
	let remaining = 400;
	const normalize = (v: unknown, depth: number): unknown => {
		if (--remaining < 0) return "[…]";
		if (depth > 6) return "[…]";
		if (typeof v === "string")
			return v.length > 4096 ? v.slice(0, 4096) + "…" : v;
		if (v === null || typeof v === "number" || typeof v === "boolean") return v;
		if (Array.isArray(v))
			return v.slice(0, 40).map((item) => normalize(item, depth + 1));
		if (typeof v === "object" && v)
			return Object.fromEntries(
				Object.entries(v)
					.slice(0, 60)
					.map(([k, val]) => [
						k,
						hidden.test(k) ? "[oculto]" : normalize(val, depth + 1),
					]),
			);
		return undefined;
	};
	try {
		if (typeof value === "string") {
			const original = value;
			try {
				value = JSON.parse(value);
			} catch {
				return original.slice(0, 16000);
			}
		}
		const normalized = normalize(value, 0);
		const text =
			typeof normalized === "string"
				? normalized
				: (JSON.stringify(normalized, null, 2) ?? "");
		return text.length > 16000 ? text.slice(0, 16000) + "\n[…]" : text;
	} catch {
		return "Resultado indisponível para visualização.";
	}
}
