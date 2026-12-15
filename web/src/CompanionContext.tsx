import { createContext, type ReactNode, useContext } from "react";

export type Personality = {
	id: string;
	label: string;
	description: string;
	style: "warm" | "playful" | "focused" | "formal" | "gentle" | "curious";
	energy: number;
};
type CompanionBot = { id: string; personality?: string[] };
const fallback: Personality[] = [
	{
		id: "acolhedor",
		label: "Acolhedor",
		description: "Recebe com atenção, calor e um sorriso.",
		style: "warm",
		energy: 0.9,
	},
	{
		id: "curioso",
		label: "Curioso",
		description: "Observa e explora com atenção.",
		style: "curious",
		energy: 1.05,
	},
];
const Context = createContext<{ catalog: Personality[]; bots: CompanionBot[] }>(
	{ catalog: fallback, bots: [] },
);
export function CompanionProvider({
	catalog,
	bots,
	children,
}: {
	catalog: Personality[];
	bots: CompanionBot[];
	children: ReactNode;
}) {
	return (
		<Context.Provider
			value={{ catalog: catalog.length ? catalog : fallback, bots }}
		>
			{children}
		</Context.Provider>
	);
}
export function usePersonality(seed: string, override?: string[]) {
	const { catalog, bots } = useContext(Context);
	const chosen = override ?? bots.find((b) => b.id === seed)?.personality ?? [];
	const ids = chosen.length
		? chosen
		: [seed === "ciatto" ? "acolhedor" : "curioso"];
	const profiles = ids.flatMap((id) => {
		const p = catalog.find((p) => p.id === id);
		return p ? [p] : [];
	});
	const traits = profiles.length ? profiles : [fallback[0]];
	return {
		traits,
		style: traits[0].style,
		energy: traits.reduce((sum, p) => sum + p.energy, 0) / traits.length,
	};
}
