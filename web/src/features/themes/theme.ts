export type ThemeMode = "system" | "dark" | "light" | "custom";

export interface ThemePreset {
	id: string;
	label: string;
	base: "dark" | "light";
	vars: Record<string, string>;
}

export const THEME_PRESETS: ThemePreset[] = [
	{
		id: "emerald-dark",
		label: "Black (Padrão Escuro)",
		base: "dark",
		vars: {
			"--v2-accent": "#f5f5f5",
			"--cw-green": "#f5f5f5",
		},
	},
	{
		id: "daylight-clean",
		label: "Daylight Minimal (Claro)",
		base: "light",
		vars: {
			"--v2-accent": "#202020",
			"--cw-green": "#202020",
		},
	},
	{
		id: "midnight-indigo",
		label: "Midnight Indigo",
		base: "dark",
		vars: {
			"--v2-bg": "#0c101b",
			"--v2-surface": "#121827",
			"--v2-surface-2": "#182135",
			"--v2-accent": "#6366f1",
			"--cw-green": "#6366f1",
			"--cw-bg": "#0c101b",
		},
	},
	{
		id: "warm-sand",
		label: "Paper & Sage",
		base: "light",
		vars: {
			"--v2-bg": "#f6f3ec",
			"--v2-surface": "#fbf9f4",
			"--v2-surface-2": "#efeadd",
			"--v2-accent": "#1f7a53",
			"--cw-green": "#1f7a53",
			"--cw-bg": "#f6f3ec",
		},
	},
];

const CSS_KEY_PATTERN = /^--[a-z0-9-]{2,64}$/i;
const SAFE_CSS_VALUE_PATTERN =
	/^#[0-9a-f]{3,8}$|^(?:rgb|rgba|hsl|hsla)\([^;{}<>]{1,64}\)$|^[a-z0-9\s.,%()-]{1,48}$/i;

export function parseCustomTheme(raw?: string): {
	valid: boolean;
	vars: Record<string, string>;
	base?: "dark" | "light";
	error?: string;
} {
	const trimmed = (raw ?? "").trim();
	if (!trimmed) {
		return { valid: true, vars: {} };
	}
	let parsed: unknown;
	try {
		parsed = JSON.parse(trimmed);
	} catch {
		return {
			valid: false,
			vars: {},
			error: "JSON inválido para tema customizado.",
		};
	}
	if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
		return {
			valid: false,
			vars: {},
			error: "O tema precisa ser um objeto JSON chave -> valor.",
		};
	}
	const vars: Record<string, string> = {};
	let base: "dark" | "light" | undefined;
	for (const [key, val] of Object.entries(parsed as Record<string, unknown>)) {
		if (key === "base" && (val === "dark" || val === "light")) {
			base = val;
			continue;
		}
		if (!CSS_KEY_PATTERN.test(key) || typeof val !== "string") {
			continue;
		}
		const cleanVal = val.trim();
		if (
			!SAFE_CSS_VALUE_PATTERN.test(cleanVal) ||
			/url\(|expression\(/i.test(cleanVal)
		) {
			continue;
		}
		vars[key] = cleanVal;
	}
	return { valid: true, vars, base };
}

export function resolveThemeMode(mode?: string): "dark" | "light" {
	if (mode === "light") return "light";
	if (mode === "dark") return "dark";
	if (
		typeof window !== "undefined" &&
		typeof window.matchMedia === "function"
	) {
		return window.matchMedia("(prefers-color-scheme: light)").matches
			? "light"
			: "dark";
	}
	return "dark";
}

const appliedKeys = new Set<string>();

export function applyTheme(
	mode?: string,
	customThemeJson?: string,
): "dark" | "light" {
	const parsed = parseCustomTheme(customThemeJson);
	const resolved = parsed.base ?? resolveThemeMode(mode);
	if (typeof document !== "undefined") {
		const root = document.documentElement;
		root.setAttribute("data-theme", resolved);
		for (const k of appliedKeys) {
			root.style.removeProperty(k);
		}
		appliedKeys.clear();
		if (parsed.valid) {
			for (const [k, v] of Object.entries(parsed.vars)) {
				root.style.setProperty(k, v);
				appliedKeys.add(k);
			}
		}
	}
	return resolved;
}
