export type TeamTask = {
	id: string;
	root_id: string;
	depth: number;
	channel_id: string;
	bot_id: string;
	sender_id?: string;
	status: string;
};
export type TeamCompletion = { id: string; members: string[] };

// A normal reply is also a runtime task. Celebrate only a real delegated chain,
// after every known step (including the coordinator callback) has succeeded.
export function completedTeamWork(
	tasks: TeamTask[],
	botIDs: Set<string>,
	channel: string,
	before: Map<string, string>,
): TeamCompletion | null {
	const chains = new Map<string, TeamTask[]>();
	for (const task of tasks) {
		if (task.channel_id !== channel || !task.root_id) continue;
		chains.set(task.root_id, [...(chains.get(task.root_id) || []), task]);
	}
	const roots: string[] = [];
	const members = new Set<string>();
	for (const [root, chain] of chains) {
		if (
			!chain.some((t) => t.depth === 0) ||
			!chain.some((t) => t.sender_id && botIDs.has(t.sender_id))
		)
			continue;
		if (!chain.every((t) => t.status === "succeeded")) continue;
		if (
			!chain.some((t) => before.has(t.id) && before.get(t.id) !== "succeeded")
		)
			continue;
		roots.push(root);
		for (const task of chain)
			if (botIDs.has(task.bot_id)) members.add(task.bot_id);
	}
	return roots.length
		? { id: roots.sort().join(","), members: [...members] }
		: null;
}
