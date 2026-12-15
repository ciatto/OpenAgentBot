export type RunState =
	| "idle"
	| "thinking"
	| "working"
	| "speaking"
	| "paused"
	| "error"
	| "celebrating"
	| "walking"
	| "playing"
	| "listening"
	| "greeting"
	| "smiling"
	| "winking"
	| "laughing"
	| "curious"
	| "idea"
	| "confident"
	| "shy"
	| "surprised"
	| "grateful"
	| "supportive"
	| "focused"
	| "handshake";

export const mascotForms = [
	"gota",
	"robo",
	"broto",
	"nuvem",
	"estrela",
	"geleia",
	"gato",
	"orbita",
] as const;
export const mascotColors = [
	{ name: "Jade", light: "#59f3b4", base: "#00d084", dark: "#009b69" },
	{ name: "Lavanda", light: "#d2c3ff", base: "#a18aff", dark: "#7458d7" },
	{ name: "Coral", light: "#ffbf9c", base: "#ff906f", dark: "#d8604e" },
	{ name: "Azul", light: "#b0e7ff", base: "#65bff5", dark: "#3485c5" },
	{ name: "Rosa", light: "#ffd0e9", base: "#f48fc3", dark: "#c75b97" },
	{ name: "Âmbar", light: "#ffe9a5", base: "#f8ca65", dark: "#cc9136" },
	{ name: "Turquesa", light: "#b5f7ed", base: "#67d5ca", dark: "#309b95" },
	{ name: "Lima", light: "#e2f9a7", base: "#afd56d", dark: "#759a42" },
] as const;

export type MascotIdentity = {
	form: (typeof mascotForms)[number];
	color: (typeof mascotColors)[number];
	variation: number;
};

function hash(value: string): number {
	let result = 2166136261;
	for (const ch of value)
		result = Math.imul(result ^ ch.charCodeAt(0), 16777619);
	return result >>> 0;
}

// Appearance comes from the immutable bot ID, never from its editable name.
// Two independent hashes and a small hue variation keep the whole family diverse.
// The coordinator retains the original Ciatto identity.
export function mascotIdentity(seed = "ciatto"): MascotIdentity {
	if (seed === "ciatto")
		return { form: "gota", color: mascotColors[0], variation: 0 };
	return {
		form: mascotForms[1 + (hash(`form:${seed}`) % (mascotForms.length - 1))],
		color:
			mascotColors[1 + (hash(`color:${seed}`) % (mascotColors.length - 1))],
		variation: hash(`character:${seed}`),
	};
}
